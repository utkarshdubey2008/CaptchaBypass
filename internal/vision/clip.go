package vision

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// MobileCLIP-S0 assets. Xenova's export is Apache-2.0; the files are cached,
// never committed.
const (
	clipBaseURL   = "https://huggingface.co/Xenova/mobileclip_s0/resolve/main"
	clipVisionRel = "onnx/vision_model_quantized.onnx"
	clipTextRel   = "onnx/text_model_quantized.onnx"
)

// CLIPPaths is where the three CLIP assets live on disk.
type CLIPPaths struct {
	Vision    string
	Text      string
	Tokenizer string
}

// EnsureCLIP downloads the MobileCLIP assets when missing.
func EnsureCLIP(ctx context.Context) (CLIPPaths, error) {
	dir := ModelDir()
	files := []struct {
		name   string
		rel    string
		min    int64
		target *string
	}{
		{"vision_model_quantized.onnx", clipVisionRel, 5 << 20, nil},
		{"text_model_quantized.onnx", clipTextRel, 20 << 20, nil},
		{"tokenizer.json", "tokenizer.json", 500 << 10, nil},
	}
	paths := CLIPPaths{
		Vision:    filepath.Join(dir, "vision_model_quantized.onnx"),
		Text:      filepath.Join(dir, "text_model_quantized.onnx"),
		Tokenizer: filepath.Join(dir, "tokenizer.json"),
	}
	for _, f := range files {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return paths, err
		}
		url := clipBaseURL + "/" + f.rel
		if _, err := ensureFile(ctx, filepath.Join(dir, f.name), url, f.min); err != nil {
			return paths, fmt.Errorf("clip asset %s: %w", f.name, err)
		}
	}
	return paths, nil
}

// CanvasRequest is one hCaptcha canvas question.
type CanvasRequest struct {
	Vision    string `json:"vision_model"`
	Text      string `json:"text_model"`
	Tokenizer string `json:"tokenizer"`
	Image     string `json:"image"`
	Task      string `json:"task"`
	Grid      int    `json:"grid,omitempty"`
	Mode      string `json:"mode,omitempty"`
	Threads   int    `json:"threads,omitempty"`
}

// CanvasAnswer is the sidecar's reply for a canvas question.
type CanvasAnswer struct {
	Mode    string    `json:"mode"`
	Cells   []int     `json:"cells"`
	Subject string    `json:"subject"`
	Scores  []float64 `json:"scores"`
	Cut     float64   `json:"cut"`
	Source  *int      `json:"source"`
	Target  *int      `json:"target"`
}

// AskCanvas reads an hCaptcha canvas through the sidecar.
func AskCanvas(ctx context.Context, png []byte, task string, grid int, mode string) (CanvasAnswer, error) {
	var out CanvasAnswer
	paths, err := EnsureCLIP(ctx)
	if err != nil {
		return out, err
	}
	if grid <= 0 {
		grid = 3
	}
	if mode == "" {
		mode = "cells"
	}
	if !Available() {
		return out, errors.New("cfvision not found: run `make rust` or set CFSOLVE_VISION_BIN")
	}
	req := CanvasRequest{
		Vision:    paths.Vision,
		Text:      paths.Text,
		Tokenizer: paths.Tokenizer,
		Image:     encodeBase64(png),
		Task:      task,
		Grid:      grid,
		Mode:      mode,
		Threads:   2,
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	err = Call(ctx, "clip", req, &out)
	return out, err
}
