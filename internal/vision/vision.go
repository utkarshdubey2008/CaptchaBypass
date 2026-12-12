// Package vision is the Go side of the cfvision sidecar.
//
// It locates the binary, materialises the ONNX Runtime shared object and the
// models on first use, and speaks the sidecar's one-request JSON protocol. No
// image maths and no cgo live here; both belong to the sidecar.
package vision

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"captchabypass/internal/engine"
)

const (
	// TileModelURL is the 14-class reCAPTCHA tile classifier.
	TileModelURL = "https://huggingface.co/VeyraAgent/cf-solver-models/resolve/main/solvers/recaptcha/models/recaptcha_cls_s.onnx"
	// TileModelName is the file name it is cached under.
	TileModelName = "recaptcha_cls_s.onnx"

	// RuntimeVersion is the ONNX Runtime release the sidecar is tested with.
	RuntimeVersion = "1.32.0"

	runtimeURL = "https://github.com/microsoft/onnxruntime/releases/download/v" +
		RuntimeVersion + "/onnxruntime-linux-x64-" + RuntimeVersion + ".tgz"
)

var (
	ensureMu   sync.Mutex
	runtimeLib string
)

// ModelDir is where models and the runtime cache live.
func ModelDir() string {
	if dir := strings.TrimSpace(os.Getenv("CFSOLVE_MODEL_DIR")); dir != "" {
		return dir
	}
	base := os.Getenv("XDG_CACHE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return filepath.Join(os.TempDir(), "captchabypass-models")
		}
		base = filepath.Join(home, ".cache")
	}
	return filepath.Join(base, "captchabypass", "models")
}

// Binary resolves the cfvision executable.
func Binary() string {
	if p := strings.TrimSpace(os.Getenv("CFSOLVE_VISION_BIN")); p != "" {
		return p
	}
	if eng := engine.Path(); eng != "" {
		sibling := filepath.Join(filepath.Dir(eng), "cfvision")
		if st, err := os.Stat(sibling); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return sibling
		}
	}
	if p, err := exec.LookPath("cfvision"); err == nil {
		return p
	}
	return ""
}

// Available reports whether the sidecar binary is present.
func Available() bool { return Binary() != "" }

// EnsureTileModel downloads the tile classifier if it is missing.
func EnsureTileModel(ctx context.Context) (string, error) {
	return ensureFile(ctx, filepath.Join(ModelDir(), TileModelName), TileModelURL, 15<<20)
}

// EnsureRuntime downloads and unpacks the ONNX Runtime shared object.
func EnsureRuntime(ctx context.Context) (string, error) {
	ensureMu.Lock()
	defer ensureMu.Unlock()
	if runtimeLib != "" {
		if st, err := os.Stat(runtimeLib); err == nil && st.Size() > 1<<20 {
			return runtimeLib, nil
		}
	}
	candidates := []string{}
	if p := strings.TrimSpace(os.Getenv("ORT_DYLIB_PATH")); p != "" {
		candidates = append(candidates, p)
	}
	if bin := Binary(); bin != "" {
		dir := filepath.Dir(bin)
		candidates = append(candidates,
			filepath.Join(dir, "libonnxruntime.so"),
			filepath.Join(dir, "libonnxruntime.so."+RuntimeVersion))
	}
	candidates = append(candidates,
		filepath.Join(ModelDir(), "libonnxruntime.so"),
		"/usr/lib/libonnxruntime.so",
		"/usr/local/lib/libonnxruntime.so")
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() && st.Size() > 1<<20 {
			runtimeLib = c
			return c, nil
		}
	}

	if runtime.GOOS != "linux" {
		return "", fmt.Errorf("onnxruntime auto-install is linux-only; set ORT_DYLIB_PATH")
	}
	target := filepath.Join(ModelDir(), "libonnxruntime.so")
	if err := os.MkdirAll(ModelDir(), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(ModelDir(), "ort-*.tgz")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := downloadTo(ctx, runtimeURL, tmp); err != nil {
		tmp.Close()
		return "", err
	}
	tmp.Close()

	if err := extractLib(tmpName, target); err != nil {
		return "", err
	}
	runtimeLib = target
	return target, nil
}

// extractLib pulls libonnxruntime.so out of the release tarball.
func extractLib(tarball, target string) error {
	f, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return errors.New("libonnxruntime.so not found in runtime archive")
		}
		if err != nil {
			return err
		}
		name := filepath.Base(hdr.Name)
		if name != "libonnxruntime.so" && !strings.HasPrefix(name, "libonnxruntime.so.") {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		out, err := os.CreateTemp(filepath.Dir(target), "ort-lib-*")
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			os.Remove(out.Name())
			return err
		}
		out.Close()
		if err := os.Rename(out.Name(), target); err != nil {
			os.Remove(out.Name())
			return err
		}
		return nil
	}
}

func ensureFile(ctx context.Context, path, url string, minSize int64) (string, error) {
	if st, err := os.Stat(path); err == nil && st.Size() >= minSize {
		return path, nil
	}
	ensureMu.Lock()
	defer ensureMu.Unlock()
	if st, err := os.Stat(path); err == nil && st.Size() >= minSize {
		return path, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "dl-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := downloadTo(ctx, url, tmp); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if st, err := os.Stat(name); err != nil || st.Size() < minSize {
		return "", fmt.Errorf("download from %s is too small", url)
	}
	if err := os.Rename(name, path); err != nil {
		return "", err
	}
	return path, nil
}

func downloadTo(ctx context.Context, url string, out io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "captchabypass/1.0")
	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: http %d", url, resp.StatusCode)
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	return nil
}

// Call runs one sidecar request and decodes its reply.
func Call(ctx context.Context, sub string, payload any, out any) error {
	bin := Binary()
	if bin == "" {
		return errors.New("cfvision not found: run `make rust` or set CFSOLVE_VISION_BIN")
	}
	lib, err := EnsureRuntime(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, sub)
	cmd.Stdin = bytes.NewReader(body)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Env = append(os.Environ(), "ORT_DYLIB_PATH="+lib)
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("cfvision %s: %s", sub, firstLine(msg))
	}
	var probe struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	raw := stdout.Bytes()
	if err := json.Unmarshal(raw, &probe); err != nil {
		return fmt.Errorf("cfvision %s: unreadable reply", sub)
	}
	if !probe.OK {
		if probe.Error == "" {
			probe.Error = "request failed"
		}
		return errors.New(probe.Error)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func encodeBase64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// TileRequest scores a grid.
type TileRequest struct {
	Model     string   `json:"model"`
	Prompt    string   `json:"prompt"`
	Threshold float64  `json:"threshold,omitempty"`
	IMGSZ     int      `json:"imgsz,omitempty"`
	Threads   int      `json:"threads,omitempty"`
	Tiles     []string `json:"tiles"`
}

// TileScore is one cell's verdict.
type TileScore struct {
	Index int     `json:"i"`
	Best  string  `json:"best"`
	P     float64 `json:"p"`
	Conf  float64 `json:"conf"`
}

// TileResult is the sidecar's reply for a grid.
type TileResult struct {
	Supported bool        `json:"supported"`
	Target    string      `json:"target"`
	Click     []int       `json:"clicked"`
	Tiles     []TileScore `json:"tiles"`
	IMGSZ     int         `json:"imgsz"`
}

// ClassifyGrid ensures the model exists, then scores every cell.
func ClassifyGrid(ctx context.Context, prompt string, tiles [][]byte, threshold float64) (TileResult, error) {
	var out TileResult
	model, err := EnsureTileModel(ctx)
	if err != nil {
		return out, err
	}
	req := TileRequest{Model: model, Prompt: prompt, Threshold: threshold}
	for _, t := range tiles {
		req.Tiles = append(req.Tiles, encodeBase64(t))
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	err = Call(ctx, "tiles", req, &out)
	return out, err
}
