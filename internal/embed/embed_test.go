package embed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTokenizer(t *testing.T) {
	vocabText := strings.Join([]string{
		"[PAD]", "[UNK]", "[CLS]", "[SEP]", "the", "dentist", "##s", "café", "cafe",
		"don", "'", "t", "4417", "##41", "##7", "un", "##believ", "##able", ".", "gdansk",
	}, "\n")
	tok := newTokenizer(vocabText)
	// Accents fold, case folds, punctuation splits, ## continues.
	got := tok.encode("The Dentists café don't 4417 unbelievable Gdańsk.", 32)
	want := []int32{2, 4, 5, 6, 8, 9, 10, 11, 12, 15, 16, 17, 19, 18, 3}
	if len(got) != len(want) {
		t.Fatalf("encode = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("encode = %v, want %v", got, want)
		}
	}
	// Unknown words are one [UNK], and the cap keeps [SEP] last.
	if got := tok.encode("zanzibar", 32); len(got) != 3 || got[1] != 1 {
		t.Fatalf("unknown = %v", got)
	}
	if got := tok.encode("the dentist the dentist the dentist", 4); len(got) != 4 || got[3] != 3 {
		t.Fatalf("capped = %v", got)
	}
}

func TestQuantiseBound(t *testing.T) {
	flat := []float32{0, 1, -1, 0.5, 0.001, -0.25, 3, -3}
	m := quantise(flat, 2, 4)
	for o := 0; o < 2; o++ {
		for i := 0; i < 4; i++ {
			back := float32(m.q[o*4+i]) * m.scale[o]
			if math.Abs(float64(back-flat[o*4+i])) > float64(m.scale[o]) {
				t.Fatalf("row %d col %d: %v back as %v", o, i, flat[o*4+i], back)
			}
		}
	}
}

func zeroModel() *Model {
	m := &Model{
		word:   qmatrix{q: make([]int8, vocab*hidden), scale: make([]float32, vocab), out: vocab, in: hidden},
		pos:    make([]float32, maxPos*hidden),
		typ:    make([]float32, hidden),
		embLnW: make([]float32, hidden),
		embLnB: make([]float32, hidden),
	}
	for i := range m.encoder {
		l := &m.encoder[i]
		for _, dst := range []struct {
			p       *matrix
			out, in int
		}{{&l.query, hidden, hidden}, {&l.key, hidden, hidden}, {&l.value, hidden, hidden},
			{&l.attnOut, hidden, hidden}, {&l.inter, inter, hidden}, {&l.out, hidden, inter}} {
			*dst.p = matrix{w: make([]float32, dst.out*dst.in), out: dst.out, in: dst.in}
		}
		l.qBias, l.kBias, l.vBias, l.attnBias = make([]float32, hidden), make([]float32, hidden), make([]float32, hidden), make([]float32, hidden)
		l.interBias = make([]float32, inter)
		l.outBias = make([]float32, hidden)
		l.ln1W, l.ln1B, l.ln2W, l.ln2B = make([]float32, hidden), make([]float32, hidden), make([]float32, hidden), make([]float32, hidden)
	}
	return m
}

func TestCacheRoundTripAndDamage(t *testing.T) {
	m := zeroModel()
	m.word.q[12345] = 7
	m.word.scale[32] = 0.25
	m.encoder[3].inter.w[999] = -0.5
	m.encoder[3].interBias[10] = 1.5
	raw := encodeCache(m)
	back, err := decodeCache(raw)
	if err != nil {
		t.Fatal(err)
	}
	if back.word.q[12345] != 7 || back.word.scale[32] != 0.25 ||
		back.encoder[3].inter.w[999] != -0.5 || back.encoder[3].interBias[10] != 1.5 {
		t.Fatal("cache round trip changed weights")
	}
	raw[len(raw)/2] ^= 0xff
	if _, err := decodeCache(raw); err == nil {
		t.Fatal("damaged cache was accepted")
	}
	if _, err := Load(t.TempDir()); err != ErrNotReady {
		t.Fatalf("empty dir Load = %v, want ErrNotReady", err)
	}
}

func TestEnsureRefusesBadDownload(t *testing.T) {
	serve := func(body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Write([]byte(body))
		}))
	}
	oldBase, oldW, oldV := sourceBase, weightsSHA, vocabSHA
	defer func() { sourceBase, weightsSHA, vocabSHA = oldBase, oldW, oldV }()

	// Hash mismatch: refused, nothing cached.
	srv := serve("not the model")
	defer srv.Close()
	sourceBase = srv.URL
	dir := t.TempDir()
	if _, err := Ensure(context.Background(), dir, nil); err == nil ||
		!strings.Contains(err.Error(), "sha256") {
		t.Fatalf("hash mismatch Ensure = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, cacheFile)); !os.IsNotExist(err) {
		t.Fatal("cache written from a bad download")
	}

	// Right hash, wrong contents: refused at parse, nothing cached.
	sum := sha256.Sum256([]byte("not the model"))
	vocabSHA, weightsSHA = hex.EncodeToString(sum[:]), hex.EncodeToString(sum[:])
	if _, err := Ensure(context.Background(), dir, nil); err == nil {
		t.Fatal("garbage model was accepted")
	}
	if _, err := os.Stat(filepath.Join(dir, cacheFile)); !os.IsNotExist(err) {
		t.Fatal("cache written from garbage")
	}
}

// TestRealModel runs only where the model files already are
// (ZMORA_EMBED_SRC=/path/to/dir holding model.safetensors+vocab.txt):
// CI and fresh installs do not download 133 MB to run tests. It is
// the correctness check against the real weights — paraphrase pairs
// must land close, unrelated pairs far — and logs the timings the
// eval report quotes.
func TestRealModel(t *testing.T) {
	src := os.Getenv("ZMORA_EMBED_SRC")
	if src == "" {
		t.Skip("ZMORA_EMBED_SRC not set")
	}
	raw, err := os.ReadFile(filepath.Join(src, "model.safetensors"))
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	m, err := fromSafetensors(raw)
	if err != nil {
		t.Fatal(err)
	}
	vocabText, err := os.ReadFile(filepath.Join(src, "vocab.txt"))
	if err != nil {
		t.Fatal(err)
	}
	m.tok = newTokenizer(string(vocabText))
	t.Logf("quantise+load: %v, cache %d bytes", time.Since(began), len(encodeCache(m)))
	if ids := m.tok.encode("The dentist", 32); len(ids) != 4 || ids[0] != 101 || ids[1] != 1996 || ids[2] != 24385 || ids[3] != 102 {
		t.Fatalf("real vocab ids = %v, want [101 1996 24385 102]", ids)
	}
	var mem runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&mem)
	t.Logf("heap with model loaded: %d MB", mem.HeapAlloc>>20)

	cos := func(a, b string) float64 {
		va, vb := m.EmbedQuery(a), m.Embed([]string{b})[0]
		var sum float64
		for i := range va {
			sum += float64(va[i]) * float64(vb[i])
		}
		return sum
	}
	pairs := []struct {
		q, doc string
		lo, hi float64
	}{
		{"when does the travel document stop being valid", "passport expiry\nNovember 2028\nThe passport expires in November 2028.", 0.55, 1},
		{"when should he see the tooth doctor again", "dentist return\nsix months after January\nDentist said return in six months, said in January.", 0.55, 1},
		{"odometer reading when the automobile was last maintained", "hatchback service odometer\n84,200 kilometres\nThe hatchback was serviced at 84,200 kilometres.", 0.55, 1},
		{"what is the truck licence plate", "home wifi password\ncorrect-horse-42\nThe home wifi password is correct-horse-42.", 0, 0.5},
		{"what is the truck licence plate", "svc17 port\n7119\nsvc17 listens on port 7119.", 0, 0.55},
	}
	for _, p := range pairs {
		got := cos(p.q, p.doc)
		t.Logf("cos %.3f  %q ~ %q", got, p.q, p.doc[:min(40, len(p.doc))])
		if got < p.lo || got > p.hi {
			t.Errorf("cos(%q, %q) = %.3f, want %.2f..%.2f", p.q, p.doc, got, p.lo, p.hi)
		}
	}
	// Query latency and batch throughput, warm.
	m.EmbedQuery("warm up")
	began = time.Now()
	for i := 0; i < 20; i++ {
		m.EmbedQuery("when does the travel document stop being valid")
	}
	t.Logf("query embed: %v each", time.Since(began)/20)
	texts := make([]string, 32)
	for i := range texts {
		texts[i] = "svc17 port\n7119\nsvc17 listens on port 7119. svc17 runs on host-17 port 7119, owner Sofia."
	}
	began = time.Now()
	m.Embed(texts)
	t.Logf("batch of 32 records: %v (%.0f records/s)", time.Since(began), 32/time.Since(began).Seconds())
}

// TestEnsureDownloads is the real first-run path, gated because it
// fetches 133 MB: ZMORA_EMBED_DOWNLOAD=/path/to/cache-dir.
func TestEnsureDownloads(t *testing.T) {
	dir := os.Getenv("ZMORA_EMBED_DOWNLOAD")
	if dir == "" {
		t.Skip("ZMORA_EMBED_DOWNLOAD not set")
	}
	began := time.Now()
	m, err := Ensure(context.Background(), dir, func(done, total int64) {
		t.Logf("fetch %d/%d", done, total)
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ensure: %v", time.Since(began))
	if v := m.EmbedQuery("when does the travel document stop being valid"); len(v) != Dim {
		t.Fatalf("vector width %d", len(v))
	}
	// Second Ensure is the cache path: no network, same answer.
	again, err := Ensure(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := m.EmbedQuery("tooth doctor"), again.EmbedQuery("tooth doctor")
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("cache load changed the model")
		}
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		info, _ := e.Info()
		t.Logf("cache file %s %d bytes", e.Name(), info.Size())
	}
}
