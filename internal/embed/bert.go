package embed

import (
	"math"
	"runtime"
	"sync"
)

// bge-small-en-v1.5 is a 12-layer BERT: 384 wide, 12 heads, 1536
// intermediate, CLS pooling, unit-normalised. On disk the weights are
// per-row int8 (a scale per output row, 34 MB); in memory the encoder
// matrices are float32 again — converting int8 inside the matmul
// inner loop measured 2.7x slower than streaming float32, and speed
// is what a question waits on. The word embeddings stay int8: they
// are looked up a row at a time, never multiplied. The int8 rounding
// costs a cosine of about 0.999 against the float model, measured in
// the eval, which ranking does not feel.

const (
	hidden   = 384
	layers   = 12
	heads    = 12
	headDim  = hidden / heads
	inter    = 1536
	vocab    = 30522
	maxPos   = 512
	lnEps    = 1e-12
	maxQuery = 128 // tokens a question is cut to
	maxText  = 384 // tokens a record is cut to
)

// Dim is the width of one embedding.
const Dim = hidden

type matrix struct {
	w   []float32 // [out][in], row-major
	out int
	in  int
}

// qmatrix is a matrix kept int8, for the word embeddings.
type qmatrix struct {
	q     []int8
	scale []float32
	out   int
	in    int
}

type layer struct {
	query, key, value, attnOut, inter, out matrix
	qBias, kBias, vBias, attnBias          []float32
	interBias, outBias                     []float32
	ln1W, ln1B, ln2W, ln2B                 []float32
}

// Model is the loaded embedding model. Embed is safe to call from
// several goroutines; calls queue on one lock so a background indexing
// batch and a question do not oversubscribe the machine, and the
// daemon indexes in small batches so a question never waits long.
type Model struct {
	tok     *tokenizer
	word    qmatrix // vocab x hidden
	pos     []float32
	typ     []float32 // token type 0 only; memory text is one segment
	embLnW  []float32
	embLnB  []float32
	encoder [layers]layer
	mu      sync.Mutex
}

// QueryPrefix is what bge asks in front of a question (not in front of
// the records) for retrieval. Whether it earns its place here is
// measured in the paraphrase eval; the daemon applies it to questions.
const QueryPrefix = "Represent this sentence for searching relevant passages: "

// Embed turns texts into unit vectors, one per text. A text that
// tokenises to nothing still gets the [CLS][SEP] vector; callers pass
// real text.
func (m *Model) Embed(texts []string) [][]float32 {
	return m.embed(texts, maxText)
}

// EmbedQuery is Embed for a question: the retrieval prefix bge asks
// for, and a shorter cap. Records are embedded without the prefix.
func (m *Model) EmbedQuery(text string) []float32 {
	return m.embed([]string{QueryPrefix + text}, maxQuery)[0]
}

func (m *Model) embed(texts []string, most int) [][]float32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	seqs := make([][]int32, len(texts))
	total := 0
	for i, text := range texts {
		seqs[i] = m.tok.encode(text, most)
		total += len(seqs[i])
	}
	x := make([]float32, total*hidden)
	at := 0
	for _, seq := range seqs {
		for pos, id := range seq {
			row := x[at*hidden : (at+1)*hidden]
			scale := m.word.scale[id]
			q := m.word.q[int(id)*hidden : (int(id)+1)*hidden]
			for i := 0; i < hidden; i++ {
				row[i] = float32(q[i])*scale + m.pos[pos*hidden+i] + m.typ[i]
			}
			at++
		}
	}
	layerNorm(x, total, m.embLnW, m.embLnB)
	for li := range m.encoder {
		m.runLayer(&m.encoder[li], x, seqs, total)
	}
	out := make([][]float32, len(seqs))
	at = 0
	for i, seq := range seqs {
		v := make([]float32, hidden)
		copy(v, x[at*hidden:(at+1)*hidden]) // CLS pooling
		unit(v)
		out[i] = v
		at += len(seq)
	}
	return out
}

func (m *Model) runLayer(l *layer, x []float32, seqs [][]int32, total int) {
	q := dense(x, total, &l.query, l.qBias)
	k := dense(x, total, &l.key, l.kBias)
	v := dense(x, total, &l.value, l.vBias)
	ctx := make([]float32, total*hidden)
	// Attention is per sequence and per head; sequences are short, so
	// the score matrix is built a head at a time in a scratch row.
	at := 0
	for _, seq := range seqs {
		n := len(seq)
		for h := 0; h < heads; h++ {
			off := h * headDim
			for i := 0; i < n; i++ {
				scores := make([]float64, n)
				best := math.Inf(-1)
				for j := 0; j < n; j++ {
					var sum float64
					qr := q[(at+i)*hidden+off:]
					kr := k[(at+j)*hidden+off:]
					for d := 0; d < headDim; d++ {
						sum += float64(qr[d]) * float64(kr[d])
					}
					scores[j] = sum / math.Sqrt(headDim)
					best = math.Max(best, scores[j])
				}
				var denom float64
				for j := range scores {
					scores[j] = math.Exp(scores[j] - best)
					denom += scores[j]
				}
				row := ctx[(at+i)*hidden+off:]
				for j := 0; j < n; j++ {
					w := float32(scores[j] / denom)
					vr := v[(at+j)*hidden+off:]
					for d := 0; d < headDim; d++ {
						row[d] += w * vr[d]
					}
				}
			}
		}
		at += n
	}
	addDense(x, ctx, total, &l.attnOut, l.attnBias)
	layerNorm(x, total, l.ln1W, l.ln1B)
	mid := dense(x, total, &l.inter, l.interBias)
	for i, val := range mid {
		mid[i] = gelu(val)
	}
	addDense(x, mid, total, &l.out, l.outBias)
	layerNorm(x, total, l.ln2W, l.ln2B)
}

// dense is y = x·Wᵀ + b for x [n][in], W [out][in].
func dense(x []float32, n int, w *matrix, bias []float32) []float32 {
	y := make([]float32, n*w.out)
	matmul(x, n, w, y)
	for t := 0; t < n; t++ {
		row := y[t*w.out : (t+1)*w.out]
		for o := range row {
			row[o] += bias[o]
		}
	}
	return y
}

// addDense adds x·Wᵀ + b into dst in place (the residual branch).
func addDense(dst, x []float32, n int, w *matrix, bias []float32) {
	y := dense(x, n, w, bias)
	for i := range dst {
		dst[i] += y[i]
	}
}

func matmul(x []float32, n int, w *matrix, y []float32) {
	workers := min(runtime.GOMAXPROCS(0), 8)
	if n*w.out < 1<<16 {
		workers = 1
	}
	var wg sync.WaitGroup
	for s := 0; s < workers; s++ {
		lo, hi := w.out*s/workers, w.out*(s+1)/workers
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := 0; t < n; t++ {
				xr := x[t*w.in : (t+1)*w.in]
				yr := y[t*w.out : (t+1)*w.out]
				for o := lo; o < hi; o++ {
					wr := w.w[o*w.in : (o+1)*w.in]
					var a, b, c, d float32
					i := 0
					for ; i+4 <= w.in; i += 4 {
						a += xr[i] * wr[i]
						b += xr[i+1] * wr[i+1]
						c += xr[i+2] * wr[i+2]
						d += xr[i+3] * wr[i+3]
					}
					sum := a + b + c + d
					for ; i < w.in; i++ {
						sum += xr[i] * wr[i]
					}
					yr[o] = sum
				}
			}
		}()
	}
	wg.Wait()
}

func layerNorm(x []float32, n int, w, b []float32) {
	for t := 0; t < n; t++ {
		row := x[t*hidden : (t+1)*hidden]
		var mean float64
		for _, val := range row {
			mean += float64(val)
		}
		mean /= hidden
		var variance float64
		for _, val := range row {
			d := float64(val) - mean
			variance += d * d
		}
		inv := 1 / math.Sqrt(variance/hidden+lnEps)
		for i, val := range row {
			row[i] = float32((float64(val)-mean)*inv)*w[i] + b[i]
		}
	}
}

func gelu(x float32) float32 {
	return float32(0.5 * float64(x) * (1 + math.Erf(float64(x)/math.Sqrt2)))
}

func unit(v []float32) {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
}
