package shapes

import (
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sync"
)

// The digit recogniser. The reference fits an RBF SVM over 618-feature vectors
// with StandardScaler in front and a one-vs-one vote at the end. The trained
// support vectors are shipped as an asset so the service does not need a font
// rasteriser, a training pass or Python at run time; the inference path is the
// same libsvm arithmetic sklearn produces.
//
//go:embed assets/svm.bin.gz
var svmAsset []byte

// SVM is a one-vs-one RBF classifier in libsvm layout.
type SVM struct {
	Gamma float64
	Mean  []float32 // scaler mean
	Scale []float32 // scaler scale
	// SupportVectors holds every support vector in standardised space, class by
	// class; Support[i] is the count for Classes[i] and the offsets follow.
	SupportVectors []float32
	Classes        []int32
	Support        []int32
	// Dual is (classes-1) x total_support, the libsvm coefficient matrix.
	Dual      []float32
	Intercept []float32
	Dims      int
}

var (
	svmOnce sync.Once
	svmInst *SVM
	svmErr  error
)

// DefaultSVM returns the shipped recogniser, decoding the asset once.
func DefaultSVM() (*SVM, error) {
	svmOnce.Do(func() {
		svmInst, svmErr = LoadSVM(svmAsset)
	})
	return svmInst, svmErr
}

// LoadSVM decodes the gzipped asset format.
func LoadSVM(gz []byte) (*SVM, error) {
	zr, err := gzip.NewReader(newByteReader(gz))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	raw, err := io.ReadAll(zr)
	if err != nil {
		return nil, err
	}
	if len(raw) < 26 || string(raw[:4]) != "CBS2" {
		return nil, errors.New("svm asset: bad magic")
	}
	r := newCursor(raw[4:])
	dims := int(r.u32())
	nSV := int(r.u32())
	nClass := int(r.u32())
	dualRows := int(r.u32())
	nInter := int(r.u32())
	gamma := float64(r.f32())

	m := &SVM{
		Gamma:          gamma,
		Dims:           dims,
		SupportVectors: make([]float32, nSV*dims),
		Classes:        make([]int32, nClass),
		Support:        make([]int32, nClass),
		Dual:           make([]float32, dualRows*nSV),
		Intercept:      make([]float32, nInter),
		Mean:           make([]float32, dims),
		Scale:          make([]float32, dims),
	}
	for i := range m.Classes {
		m.Classes[i] = int32(r.u32())
	}
	for i := range m.Support {
		m.Support[i] = int32(r.u32())
	}
	for i := range m.Intercept {
		m.Intercept[i] = r.f32()
	}
	for i := range m.Dual {
		m.Dual[i] = r.f32()
	}
	for i := range m.SupportVectors {
		m.SupportVectors[i] = r.f32()
	}
	for i := range m.Mean {
		m.Mean[i] = r.f32()
	}
	for i := range m.Scale {
		m.Scale[i] = r.f32()
	}
	if r.err != nil {
		return nil, r.err
	}
	if total := int(sumInt32(m.Support)); total != nSV {
		return nil, fmt.Errorf("svm asset: support %d vs %d vectors", total, nSV)
	}
	return m, nil
}

// Predict is the libsvm one-vs-one vote over the nine digit classes.
func (m *SVM) Predict(f []float32) int {
	if len(f) != m.Dims {
		return 0
	}
	kernel := make([]float64, len(m.SupportVectors)/m.Dims)
	for t := 0; t < len(kernel); t++ {
		row := m.SupportVectors[t*m.Dims : (t+1)*m.Dims]
		d := 0.0
		for q := 0; q < m.Dims; q++ {
			v := (float64(f[q])-float64(m.Mean[q]))/float64(m.Scale[q]) - float64(row[q])
			d += v * v
		}
		kernel[t] = math.Exp(-m.Gamma * d)
	}

	nClass := len(m.Classes)
	votes := make([]int, nClass)
	start := make([]int, nClass)
	for i := 1; i < nClass; i++ {
		start[i] = start[i-1] + int(m.Support[i-1])
	}
	p := 0
	for i := 0; i < nClass; i++ {
		for j := i + 1; j < nClass; j++ {
			s := 0.0
			// Coefficients for class i live in row j-1, for class j in row i,
			// which is the libsvm storage convention.
			for k := 0; k < int(m.Support[i]); k++ {
				s += float64(m.Dual[(j-1)*len(kernel)+start[i]+k]) * kernel[start[i]+k]
			}
			for k := 0; k < int(m.Support[j]); k++ {
				s += float64(m.Dual[i*len(kernel)+start[j]+k]) * kernel[start[j]+k]
			}
			s += float64(m.Intercept[p])
			if s > 0 {
				votes[i]++
			} else {
				votes[j]++
			}
			p++
		}
	}
	best := 0
	for i := range votes {
		if votes[i] > votes[best] {
			best = i
		}
	}
	return int(m.Classes[best])
}

type byteReader struct {
	b []byte
	i int
}

func newByteReader(b []byte) *byteReader { return &byteReader{b: b} }

func (r *byteReader) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

// cursor walks a byte slice with sticky error reporting, so a truncated asset
// fails once at the end instead of at every read.
type cursor struct {
	b   []byte
	i   int
	err error
}

func newCursor(b []byte) *cursor { return &cursor{b: b} }

func (c *cursor) take(n int) []byte {
	if c.err != nil {
		return make([]byte, n)
	}
	if c.i+n > len(c.b) {
		c.err = errors.New("svm asset: truncated")
		return make([]byte, n)
	}
	out := c.b[c.i : c.i+n]
	c.i += n
	return out
}

func (c *cursor) u32() uint32 { return binary.LittleEndian.Uint32(c.take(4)) }

func (c *cursor) f32() float32 { return math.Float32frombits(c.u32()) }

func sumInt32(v []int32) int64 {
	var s int64
	for _, x := range v {
		s += int64(x)
	}
	return s
}
