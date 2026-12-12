// Package friendly solves the Friendly Captcha proof-of-work.
//
// One puzzle in, one answer string out. The work is BLAKE2b-256 over a 128-byte
// buffer with a trailing counter; the only hard part is doing enough hashes fast
// enough, so the block loop runs one goroutine per block and the blocks are
// independent by construction.
//
// Measured on a live puzzle from api.friendlycaptcha.com (51 blocks, difficulty
// 157, threshold 5311): 38 s single-threaded, 6.5 s on 8 cores.
package friendly

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/blake2b"

	"captchabypass/internal/envelope"
	"captchabypass/internal/httpx"
	"captchabypass/internal/registry"
)

const (
	challengeBytes = 128
	expiryOffset   = 13
	countOffset    = 14
	difficultyAt   = 15
	signatureBytes = 8

	// solverID is reported in the diagnostics blob: 1 = reference solver.
	solverID = 1
)

var apiEndpoints = map[string]string{
	"global": "https://api.friendlycaptcha.com",
	"eu":     "https://eu-api.friendlycaptcha.com",
}

// Meta is the decoded puzzle header.
type Meta struct {
	Signature  string
	Body       string
	Payload    []byte
	Count      int
	Difficulty int
	Threshold  uint32
	ExpiryMS   int64
}

// Result is the answer plus everything worth reporting.
type Result struct {
	Token      string
	Blocks     int
	Difficulty int
	Threshold  uint32
	ExpiryMS   int64
	Signature  string
	SolveMS    int64
	Workers    int
}

// Solver implements the registry interface.
type Solver struct {
	Workers int // 0 means one per CPU, capped at 8
}

// Name reports the canonical family name.
func (Solver) Name() string { return "friendlycaptcha" }

// Modes lists the type spellings this solver answers.
func (Solver) Modes() []string { return []string{"friendlycaptcha"} }

// Solve is the registry entry point.
func (s Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope {
	start := time.Now()
	puzzle := req.Extra["puzzle"]
	endpoint := firstNonEmpty(req.Extra["api_endpoint"], req.Extra["endpoint"], "global")
	if puzzle == "" {
		if req.SiteKey == "" {
			return envelope.Failed("friendlycaptcha", "pass `sitekey`, or a ready-made `puzzle`").Done(start)
		}
		origin := firstNonEmpty(req.Host, req.URL)
		var err error
		puzzle, err = Fetch(ctx, req.SiteKey, endpoint, req.Proxy, origin, req.Timeout)
		if err != nil {
			e := envelope.Failed("friendlycaptcha", err.Error())
			e.Proxy = registry.RedactProxy(req.Proxy)
			return e.Done(start)
		}
	}

	workers := s.Workers
	if v := req.Extra["workers"]; v != "" {
		fmt.Sscanf(v, "%d", &workers)
	}
	out, err := SolvePuzzle(puzzle, workers, 0)
	if err != nil {
		return envelope.Failed("friendlycaptcha", err.Error()).Done(start)
	}
	e := envelope.Solved("friendlycaptcha", out.Token)
	e.Method = "friendlycaptcha-pow"
	e.Detail = map[string]any{
		"blocks":     out.Blocks,
		"difficulty": out.Difficulty,
		"threshold":  out.Threshold,
		"expiry_ms":  out.ExpiryMS,
		"solve_ms":   out.SolveMS,
		"workers":    out.Workers,
		"endpoint":   endpoint,
	}
	return e.Done(start)
}

// ParsePuzzle splits and decodes a puzzle string into what the solver needs.
func ParsePuzzle(puzzle string) (Meta, error) {
	var m Meta
	text := strings.TrimSpace(puzzle)
	signature, body, ok := strings.Cut(text, ".")
	if !ok || signature == "" || body == "" {
		return m, fmt.Errorf("puzzle must look like '<signature>.<base64>'")
	}
	payload, err := decodeB64(body)
	if err != nil {
		return m, fmt.Errorf("puzzle payload is not base64: %w", err)
	}
	if len(payload) <= difficultyAt {
		return m, fmt.Errorf("puzzle payload is %d bytes, too short", len(payload))
	}
	count := int(payload[countOffset])
	if count == 0 {
		count = 1
	}
	diff := int(payload[difficultyAt])
	m = Meta{
		Signature:  signature,
		Body:       body,
		Payload:    payload,
		Count:      count,
		Difficulty: diff,
		Threshold:  threshold(diff),
		ExpiryMS:   int64(payload[expiryOffset]) * 300000,
	}
	return m, nil
}

// threshold is the 32-bit ceiling a block digest must sit under.
func threshold(difficulty int) uint32 {
	if difficulty < 0 {
		difficulty = 0
	}
	if difficulty > 255 {
		difficulty = 255
	}
	v := math.Pow(2.0, (255.999-float64(difficulty))/8.0)
	if v >= math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

// SolvePuzzle solves one puzzle and returns the answer plus reporting data.
func SolvePuzzle(puzzle string, workers int, budgetMS int64) (Result, error) {
	var out Result
	started := time.Now()
	meta, err := ParsePuzzle(puzzle)
	if err != nil {
		return out, err
	}
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers > 8 {
			workers = 8
		}
	}
	if workers > meta.Count {
		workers = meta.Count
	}
	if workers < 1 {
		workers = 1
	}

	solutions, err := solveBlocks(meta.Payload, meta.Count, meta.Threshold, workers)
	if err != nil {
		return out, err
	}

	joined := make([]byte, 0, len(solutions)*8)
	for _, block := range solutions {
		joined = append(joined, block...)
	}

	elapsedMS := time.Since(started).Milliseconds()
	if budgetMS > 0 && elapsedMS > budgetMS {
		elapsedMS = budgetMS
	}
	diagnostics := []byte{solverID, byte(elapsedMS & 0xFF), byte((elapsedMS >> 8) & 0xFF)}

	out = Result{
		Token: strings.Join([]string{
			meta.Signature,
			meta.Body,
			base64.StdEncoding.EncodeToString(joined),
			base64.StdEncoding.EncodeToString(diagnostics),
		}, "."),
		Blocks:     len(solutions),
		Difficulty: meta.Difficulty,
		Threshold:  meta.Threshold,
		ExpiryMS:   meta.ExpiryMS,
		Signature:  fmt.Sprintf("%x", meta.Payload[len(meta.Payload)-signatureBytes:]),
		SolveMS:    time.Since(started).Milliseconds(),
		Workers:    workers,
	}
	return out, nil
}

// solveBlocks runs one goroutine per block and collects the answers in order.
func solveBlocks(payload []byte, count int, threshold uint32, workers int) ([][]byte, error) {
	results := make([][]byte, count)
	jobs := make(chan int, count)
	for i := 0; i < count; i++ {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	var mu sync.Mutex
	var missing []int
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for index := range jobs {
				block, ok := solveBlock(payload, index, threshold)
				if !ok {
					mu.Lock()
					missing = append(missing, index)
					mu.Unlock()
					continue
				}
				results[index] = block
			}
		}()
	}
	wg.Wait()
	if len(missing) > 0 {
		return nil, fmt.Errorf("no counter found for %d block(s)", len(missing))
	}
	return results, nil
}

// solveBlock finds the counter for one 8-byte block.
//
// Buffer layout, as the widget defines it:
//
//	[0:120]  puzzle payload
//	[120]    block index
//	[121:123] zero
//	[123]    high byte of the counter space
//	[124:128] counter, little endian
func solveBlock(payload []byte, index int, threshold uint32) ([]byte, bool) {
	buf := make([]byte, challengeBytes)
	copy(buf, payload)
	buf[120] = byte(index)

	for high := 0; high < 256; high++ {
		buf[123] = byte(high)
		for counter := uint32(0); counter < math.MaxUint32; counter++ {
			buf[124] = byte(counter)
			buf[125] = byte(counter >> 8)
			buf[126] = byte(counter >> 16)
			buf[127] = byte(counter >> 24)
			sum := blake2b.Sum256(buf)
			if binary.LittleEndian.Uint32(sum[:4]) < threshold {
				out := make([]byte, 8)
				copy(out, buf[120:128])
				return out, true
			}
		}
	}
	return nil, false
}

// Fetch asks the API for a puzzle.
func Fetch(ctx context.Context, sitekey, endpoint, proxy, origin string, timeout int) (string, error) {
	base, ok := apiEndpoints[strings.ToLower(endpoint)]
	if !ok {
		base = apiEndpoints["global"]
	}
	client, err := httpx.Borrow(proxy, httpx.DefaultUA)
	if err != nil {
		return "", err
	}
	headers := map[string]string{"Accept": "application/json"}
	if origin != "" {
		if !strings.Contains(origin, "://") {
			origin = "https://" + origin
		}
		headers["Origin"] = origin
		headers["Referer"] = strings.TrimSuffix(origin, "/") + "/"
	}
	tctx, cancel := context.WithTimeout(ctx, time.Duration(max(timeout, 10))*time.Second)
	defer cancel()
	resp, err := client.Get(tctx, base+"/api/v1/puzzle?sitekey="+url.QueryEscape(sitekey), headers)
	if err != nil {
		return "", fmt.Errorf("puzzle request failed: %w", err)
	}
	var doc struct {
		Success bool `json:"success"`
		Data    struct {
			Puzzle string `json:"puzzle"`
		} `json:"data"`
		Errors []string `json:"errors"`
	}
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return "", fmt.Errorf("puzzle endpoint returned no JSON (status %d)", resp.Status)
	}
	if !doc.Success {
		joined := strings.Join(doc.Errors, ", ")
		if joined == "" {
			joined = "unknown"
		}
		return "", fmt.Errorf("puzzle refused: %s", joined)
	}
	if doc.Data.Puzzle == "" {
		return "", fmt.Errorf("puzzle response carried no puzzle")
	}
	return doc.Data.Puzzle, nil
}

func decodeB64(text string) ([]byte, error) {
	padded := text + strings.Repeat("=", (4-len(text)%4)%4)
	return base64.StdEncoding.DecodeString(padded)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
