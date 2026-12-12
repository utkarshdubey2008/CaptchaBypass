package vision

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// ddddocr ships its CTC recogniser inside the wheel, so the wheel is the
// distribution channel. The default engine (the "old" model) is the one the
// 8210-entry charset was trained for.
const (
	ddddocrVersion = "1.6.1"
	ddddocrPyPI    = "https://pypi.org/pypi/ddddocr/" + ddddocrVersion + "/json"
	OCRModelName   = "ddddocr_common_old.onnx"
	ocrWheelMember = "ddddocr/common_old.onnx"
)

// OCResult is one reading.
type OCResult struct {
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
	Indices    []int   `json:"indices"`
	Steps      int     `json:"steps"`
}

// EnsureOCR extracts the CTC model from the ddddocr wheel.
func EnsureOCR(ctx context.Context) (string, error) {
	target := filepath.Join(ModelDir(), OCRModelName)
	if st, err := os.Stat(target); err == nil && st.Size() > 10<<20 {
		return target, nil
	}
	ensureMu.Lock()
	defer ensureMu.Unlock()
	if st, err := os.Stat(target); err == nil && st.Size() > 10<<20 {
		return target, nil
	}
	if err := os.MkdirAll(ModelDir(), 0o755); err != nil {
		return "", err
	}
	wheelURL, err := ddddocrWheelURL(ctx)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(ModelDir(), "ddddocr-*.whl")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := downloadTo(ctx, wheelURL, tmp); err != nil {
		tmp.Close()
		return "", err
	}
	tmp.Close()

	zr, err := zip.OpenReader(name)
	if err != nil {
		return "", fmt.Errorf("wheel is not a zip: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != ocrWheelMember {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		out, err := os.CreateTemp(ModelDir(), "ocr-*")
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(out, rc); err != nil {
			out.Close()
			os.Remove(out.Name())
			return "", err
		}
		out.Close()
		if err := os.Rename(out.Name(), target); err != nil {
			os.Remove(out.Name())
			return "", err
		}
		return target, nil
	}
	return "", fmt.Errorf("%s not found in the ddddocr wheel", ocrWheelMember)
}

func ddddocrWheelURL(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ddddocrPyPI, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "captchabypass/1.0")
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("pypi: http %d", resp.StatusCode)
	}
	var meta struct {
		URLs []struct {
			Filename string `json:"filename"`
			URL      string `json:"url"`
		} `json:"urls"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return "", err
	}
	for _, u := range meta.URLs {
		if filepath.Ext(u.Filename) == ".whl" {
			return u.URL, nil
		}
	}
	return "", errors.New("no wheel published for ddddocr " + ddddocrVersion)
}

// AskOCR reads a raster with the CTC engine.
func AskOCR(ctx context.Context, png []byte) (OCResult, error) {
	var out OCResult
	if !Available() {
		return out, errors.New("cfvision not found: run `make rust` or set CFSOLVE_VISION_BIN")
	}
	model, err := EnsureOCR(ctx)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	err = Call(ctx, "ocr", map[string]any{
		"model":   model,
		"image":   encodeBase64(png),
		"threads": 2,
	}, &out)
	return out, err
}
