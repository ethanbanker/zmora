// Package embed is memory search by meaning with no provider and no
// spend: bge-small-en-v1.5 (MIT, BAAI) running in this process, pure
// Go, so the one static binary stays one static binary. The model is
// not bundled — 133 MB in every install and every update for a feature
// some installs turn off — it is fetched once, in the background, into
// the data folder, checked against a pinned revision and sha256, then
// kept as a 34 MB int8 cache. Until it is there, or if the fetch
// fails, or the cache is damaged, memory search goes by words alone,
// exactly as it did before; nothing waits on the download and nothing
// breaks without it. The cache is not in backups (it can be fetched
// again) and deleting the folder only costs a re-fetch.
package embed

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Name is what vectors made here are filed under, so they are never
// mixed with a provider model's.
const Name = "bge-small-en-v1.5@local"

// CosineFloor is how alike a record must look to a question, in this
// model's cosine, before meaning alone may bring it into recall. bge
// cosines run high — unrelated texts sit around 0.3–0.45 — so the
// floor is calibrated on the paraphrase/abstention eval, not guessed:
// below it, a record that merely stands out from the rest is not an
// answer. Word matches are never held to it.
const CosineFloor = 0.50

const revision = "5c38ec7c405ec4b44b94cc5a9bb96e735b38267a"

var (
	sourceBase   = "https://huggingface.co/BAAI/bge-small-en-v1.5/resolve/" + revision
	weightsSHA   = "3c9f31665447c8911517620762200d2245a2518d6e7208acc78cd9db317e21ad"
	vocabSHA     = "07eced375cec144d27c900241f3e339478dec958f92fddbc551f295c992038a3"
	weightsBytes = int64(133466304)
)

const (
	cacheFile = "weights.q8"
	vocabFile = "vocab.txt"
	cacheHead = "zmora-embed-1\n"
)

// ErrNotReady is Load finding no usable cache yet. It is not a
// failure: Ensure fetches the model, or words alone carry on.
var ErrNotReady = errors.New("the local embedding model is not downloaded yet")

// Load reads the cache in dir. No network.
func Load(dir string) (*Model, error) {
	vocabText, err := os.ReadFile(filepath.Join(dir, vocabFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotReady
	}
	if err != nil {
		return nil, err
	}
	if sum := sha256.Sum256(vocabText); hex.EncodeToString(sum[:]) != vocabSHA {
		return nil, fmt.Errorf("the embedding vocabulary in %s is damaged", dir)
	}
	raw, err := os.ReadFile(filepath.Join(dir, cacheFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotReady
	}
	if err != nil {
		return nil, err
	}
	m, err := decodeCache(raw)
	if err != nil {
		return nil, err
	}
	m.tok = newTokenizer(string(vocabText))
	if len(m.tok.vocab) != vocab {
		return nil, fmt.Errorf("the embedding vocabulary has %d words, want %d", len(m.tok.vocab), vocab)
	}
	return m, nil
}

// Ensure is Load, fetching the model first if the cache is missing or
// damaged. The fetch is one 133 MB download, verified, quantised to
// the 34 MB cache, and the download is then deleted. progress, if
// given, is told bytes fetched of bytes expected.
func Ensure(ctx context.Context, dir string, progress func(done, total int64)) (*Model, error) {
	if m, err := Load(dir); err == nil {
		return m, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	vocabPath, err := fetch(ctx, dir, vocabFile, vocabSHA, progress)
	if err != nil {
		return nil, err
	}
	defer os.Remove(vocabPath)
	vocabText, err := os.ReadFile(vocabPath)
	if err != nil {
		return nil, err
	}
	weights, err := fetch(ctx, dir, "model.safetensors", weightsSHA, progress)
	if err != nil {
		return nil, err
	}
	defer os.Remove(weights)
	raw, err := os.ReadFile(weights)
	if err != nil {
		return nil, err
	}
	m, err := fromSafetensors(raw)
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, vocabFile), vocabText); err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, cacheFile), encodeCache(m)); err != nil {
		return nil, err
	}
	return Load(dir)
}

func fetch(ctx context.Context, dir, name, wantSHA string, progress func(done, total int64)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceBase+"/"+name, nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetching the embedding model: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetching the embedding model: %s", resp.Status)
	}
	tmp, err := os.CreateTemp(dir, ".fetch-")
	if err != nil {
		return "", err
	}
	// The caller owns the file from here and removes it; on any
	// failure below, fetch removes it itself.
	keep := false
	defer func() {
		if !keep {
			os.Remove(tmp.Name())
		}
	}()
	hash := sha256.New()
	var done int64
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := tmp.Write(buf[:n]); err != nil {
				tmp.Close()
				return "", err
			}
			hash.Write(buf[:n])
			done += int64(n)
			if progress != nil && name == "model.safetensors" {
				progress(done, weightsBytes)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			tmp.Close()
			return "", fmt.Errorf("fetching the embedding model: %w", rerr)
		}
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != wantSHA {
		return "", fmt.Errorf("the embedding model download does not match its pinned sha256 (%s)", got)
	}
	keep = true
	return tmp.Name(), nil
}

func writeAtomic(path string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".write-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ---- safetensors in, int8 cache out ----

type tensorInfo struct {
	DType   string   `json:"dtype"`
	Shape   []int    `json:"shape"`
	Offsets [2]int64 `json:"data_offsets"`
}

func fromSafetensors(raw []byte) (*Model, error) {
	if len(raw) < 8 {
		return nil, errors.New("the embedding model file is too short")
	}
	headLen := binary.LittleEndian.Uint64(raw)
	if headLen > uint64(len(raw)-8) {
		return nil, errors.New("the embedding model file is damaged")
	}
	var head map[string]tensorInfo
	if err := json.Unmarshal(raw[8:8+headLen], &head); err != nil {
		return nil, fmt.Errorf("reading the embedding model: %w", err)
	}
	body := raw[8+headLen:]
	get := func(name string, shape ...int) ([]float32, error) {
		info, ok := head[name]
		if !ok || info.DType != "F32" || fmt.Sprint(info.Shape) != fmt.Sprint(shape) {
			return nil, fmt.Errorf("the embedding model has no %s of shape %v", name, shape)
		}
		lo, hi := info.Offsets[0], info.Offsets[1]
		if lo < 0 || hi > int64(len(body)) || (hi-lo)%4 != 0 {
			return nil, fmt.Errorf("the embedding model tensor %s is damaged", name)
		}
		out := make([]float32, (hi-lo)/4)
		for i := range out {
			out[i] = math.Float32frombits(binary.LittleEndian.Uint32(body[lo+int64(4*i):]))
		}
		return out, nil
	}
	mat := func(name string, out, in int) (matrix, error) {
		flat, err := get(name, out, in)
		if err != nil {
			return matrix{}, err
		}
		// Through int8 and back, so the first run (from the download)
		// computes exactly what later runs (from the cache) compute.
		return dequantise(quantise(flat, out, in)), nil
	}
	m := &Model{}
	var err error
	wordFlat, err := get("embeddings.word_embeddings.weight", vocab, hidden)
	if err != nil {
		return nil, err
	}
	m.word = quantise(wordFlat, vocab, hidden)
	if m.pos, err = get("embeddings.position_embeddings.weight", maxPos, hidden); err != nil {
		return nil, err
	}
	typ, err := get("embeddings.token_type_embeddings.weight", 2, hidden)
	if err != nil {
		return nil, err
	}
	m.typ = typ[:hidden]
	if m.embLnW, err = get("embeddings.LayerNorm.weight", hidden); err != nil {
		return nil, err
	}
	if m.embLnB, err = get("embeddings.LayerNorm.bias", hidden); err != nil {
		return nil, err
	}
	for i := range m.encoder {
		l := &m.encoder[i]
		p := fmt.Sprintf("encoder.layer.%d.", i)
		steps := []struct {
			dst *matrix
			src string
			out int
			in  int
		}{
			{&l.query, p + "attention.self.query.weight", hidden, hidden},
			{&l.key, p + "attention.self.key.weight", hidden, hidden},
			{&l.value, p + "attention.self.value.weight", hidden, hidden},
			{&l.attnOut, p + "attention.output.dense.weight", hidden, hidden},
			{&l.inter, p + "intermediate.dense.weight", inter, hidden},
			{&l.out, p + "output.dense.weight", hidden, inter},
		}
		for _, s := range steps {
			if *s.dst, err = mat(s.src, s.out, s.in); err != nil {
				return nil, err
			}
		}
		vecs := []struct {
			dst *[]float32
			src string
		}{
			{&l.qBias, p + "attention.self.query.bias"},
			{&l.kBias, p + "attention.self.key.bias"},
			{&l.vBias, p + "attention.self.value.bias"},
			{&l.attnBias, p + "attention.output.dense.bias"},
			{&l.interBias, p + "intermediate.dense.bias"},
			{&l.outBias, p + "output.dense.bias"},
			{&l.ln1W, p + "attention.output.LayerNorm.weight"},
			{&l.ln1B, p + "attention.output.LayerNorm.bias"},
			{&l.ln2W, p + "output.LayerNorm.weight"},
			{&l.ln2B, p + "output.LayerNorm.bias"},
		}
		for _, s := range vecs {
			n := hidden
			if s.dst == &l.interBias {
				n = inter
			}
			if *s.dst, err = get(s.src, n); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

func dequantise(q qmatrix) matrix {
	m := matrix{w: make([]float32, q.out*q.in), out: q.out, in: q.in}
	for o := 0; o < q.out; o++ {
		for i := 0; i < q.in; i++ {
			m.w[o*q.in+i] = float32(q.q[o*q.in+i]) * q.scale[o]
		}
	}
	return m
}

func quantise(flat []float32, out, in int) qmatrix {
	m := qmatrix{q: make([]int8, out*in), scale: make([]float32, out), out: out, in: in}
	for o := 0; o < out; o++ {
		row := flat[o*in : (o+1)*in]
		var peak float32
		for _, x := range row {
			peak = max(peak, float32(math.Abs(float64(x))))
		}
		scale := peak / 127
		if scale == 0 {
			scale = 1
		}
		m.scale[o] = scale
		for i, x := range row {
			m.q[o*in+i] = int8(math.Round(float64(x / scale)))
		}
	}
	return m
}

// The cache is the matrices and vectors in one fixed order, with a
// sha256 trailer: any damage and Load refuses, Ensure re-fetches.

func encodeCache(m *Model) []byte {
	var buf []byte
	buf = append(buf, cacheHead...)
	putQ := func(w qmatrix) {
		for _, s := range w.scale {
			buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(s))
		}
		for _, q := range w.q {
			buf = append(buf, byte(q))
		}
	}
	putMat := func(w matrix) { putQ(quantise(w.w, w.out, w.in)) }
	putVec := func(v []float32) {
		for _, x := range v {
			buf = binary.LittleEndian.AppendUint32(buf, math.Float32bits(x))
		}
	}
	putQ(m.word)
	putVec(m.pos)
	putVec(m.typ)
	putVec(m.embLnW)
	putVec(m.embLnB)
	for i := range m.encoder {
		l := &m.encoder[i]
		for _, w := range []matrix{l.query, l.key, l.value, l.attnOut, l.inter, l.out} {
			putMat(w)
		}
		for _, v := range [][]float32{l.qBias, l.kBias, l.vBias, l.attnBias, l.interBias, l.outBias, l.ln1W, l.ln1B, l.ln2W, l.ln2B} {
			putVec(v)
		}
	}
	sum := sha256.Sum256(buf)
	return append(buf, sum[:]...)
}

func decodeCache(raw []byte) (*Model, error) {
	if len(raw) < len(cacheHead)+sha256.Size || string(raw[:len(cacheHead)]) != cacheHead {
		return nil, errors.New("the embedding model cache is damaged")
	}
	body, trailer := raw[:len(raw)-sha256.Size], raw[len(raw)-sha256.Size:]
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != hex.EncodeToString(trailer) {
		return nil, errors.New("the embedding model cache is damaged")
	}
	at := len(cacheHead)
	take := func(n int) []byte {
		if at+n > len(body) {
			return nil
		}
		b := body[at : at+n]
		at += n
		return b
	}
	getQ := func(out, in int) (qmatrix, bool) {
		scales, qs := take(4*out), take(out*in)
		if scales == nil || qs == nil {
			return qmatrix{}, false
		}
		m := qmatrix{q: make([]int8, out*in), scale: make([]float32, out), out: out, in: in}
		for i := range m.scale {
			m.scale[i] = math.Float32frombits(binary.LittleEndian.Uint32(scales[4*i:]))
		}
		for i, b := range qs {
			m.q[i] = int8(b)
		}
		return m, true
	}
	getMat := func(out, in int) (matrix, bool) {
		q, ok := getQ(out, in)
		if !ok {
			return matrix{}, false
		}
		return dequantise(q), true
	}
	getVec := func(n int) ([]float32, bool) {
		raw := take(4 * n)
		if raw == nil {
			return nil, false
		}
		out := make([]float32, n)
		for i := range out {
			out[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:]))
		}
		return out, true
	}
	m := &Model{}
	ok := true
	if m.word, ok = getQ(vocab, hidden); !ok {
		return nil, errors.New("the embedding model cache is damaged")
	}
	for _, dst := range []struct {
		p *[]float32
		n int
	}{{&m.pos, maxPos * hidden}, {&m.typ, hidden}, {&m.embLnW, hidden}, {&m.embLnB, hidden}} {
		if *dst.p, ok = getVec(dst.n); !ok {
			return nil, errors.New("the embedding model cache is damaged")
		}
	}
	for i := range m.encoder {
		l := &m.encoder[i]
		for _, dst := range []struct {
			p       *matrix
			out, in int
		}{{&l.query, hidden, hidden}, {&l.key, hidden, hidden}, {&l.value, hidden, hidden},
			{&l.attnOut, hidden, hidden}, {&l.inter, inter, hidden}, {&l.out, hidden, inter}} {
			if *dst.p, ok = getMat(dst.out, dst.in); !ok {
				return nil, errors.New("the embedding model cache is damaged")
			}
		}
		for _, dst := range []struct {
			p *[]float32
			n int
		}{{&l.qBias, hidden}, {&l.kBias, hidden}, {&l.vBias, hidden}, {&l.attnBias, hidden},
			{&l.interBias, inter}, {&l.outBias, hidden}, {&l.ln1W, hidden}, {&l.ln1B, hidden},
			{&l.ln2W, hidden}, {&l.ln2B, hidden}} {
			if *dst.p, ok = getVec(dst.n); !ok {
				return nil, errors.New("the embedding model cache is damaged")
			}
		}
	}
	if at != len(body) {
		return nil, errors.New("the embedding model cache is damaged")
	}
	return m, nil
}
