package hand

// Media and office tools, local and keyless. Documents are made in
// this binary (internal/office) and land through the same scope/copy
// machinery as file_write. Reading a document or a picture's words
// reuses the jailed attachment reader, tesseract included where the
// machine has it. Transcription and speech use programs the machine
// may have — whisper.cpp with a model file, piper with a voice, or
// espeak-ng — run through the same trusted/sandboxed shell paths as
// any command, and say plainly what is missing when they are not
// there. Nothing here calls a service, needs a key, or downloads a
// model: a missing piece is named, never fetched behind a person's
// back.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	officepkg "zmora/internal/office"
)

func isMediaTool(tool string) bool {
	switch tool {
	case "document_make", "document_read", "image_edit", "transcribe", "speak":
		return true
	}
	return false
}

// mediaWrites land a file, so they take file_write's prepare checks.
func mediaWrites(tool string) bool {
	return tool == "document_make" || tool == "image_edit"
}

type mediaInput struct {
	Path    string `json:"path"`
	Out     string `json:"out"`
	Title   string `json:"title"`
	Text    string `json:"text"`
	Sheets  string `json:"sheets"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Crop    string `json:"crop"`
	Quality int    `json:"quality"`
	Lang    string `json:"lang"`
	Voice   string `json:"voice"`
	Rate    int    `json:"rate"`
}

func (s *Server) mediaTool(work string, req Request) (runner, time.Duration, error) {
	var in mediaInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, 0, err
	}
	timeout := 2 * time.Minute
	run := func(ctx context.Context, out io.Writer, stopped func() bool) result {
		fail := func(err error) result { return result{code: 1, err: err.Error()} }
		switch req.Tool {
		case "document_make":
			made, what, err := makeDocument(in)
			if err != nil {
				return fail(err)
			}
			return s.writeFile(work, req, in.Path, nil, nil, nil, made, what, out, stopped)
		case "image_edit":
			made, what, err := s.editImage(work, req, in)
			if err != nil {
				return fail(err)
			}
			return s.writeFile(work, req, in.Out, nil, nil, nil, made, what, out, stopped)
		case "document_read":
			text, err := s.readDocument(ctx, work, req, in.Path)
			if err != nil {
				return fail(err)
			}
			fmt.Fprint(out, text)
			return result{}
		}
		return fail(fmt.Errorf("unknown media tool %q", req.Tool))
	}
	return run, timeout, nil
}

const maxDocumentText = 2 << 20

func makeDocument(in mediaInput) ([]byte, string, error) {
	ext := strings.ToLower(path.Ext(strings.TrimSpace(in.Path)))
	if len(in.Text) > maxDocumentText || len(in.Sheets) > maxDocumentText {
		return nil, "", fmt.Errorf("that is over %d bytes of text; split the document", maxDocumentText)
	}
	blocks := len(officepkg.Parse(in.Text))
	switch ext {
	case ".docx":
		if strings.TrimSpace(in.Text) == "" {
			return nil, "", fmt.Errorf("document_make %s needs text: the document in markdown (# headings, - bullets, | tables |)", in.Path)
		}
		b, err := officepkg.DOCX(in.Title, in.Text)
		return b, fmt.Sprintf("Word document, %d blocks", blocks), err
	case ".pdf":
		if strings.TrimSpace(in.Text) == "" {
			return nil, "", fmt.Errorf("document_make %s needs text: the document in markdown (# headings, - bullets, | tables |)", in.Path)
		}
		b, err := officepkg.PDF(in.Title, in.Text)
		return b, fmt.Sprintf("PDF, %d blocks; letters outside WinAnsi are transliterated — a .docx keeps everything", blocks), err
	case ".pptx":
		if strings.TrimSpace(in.Text) == "" {
			return nil, "", fmt.Errorf("document_make %s needs text: markdown where each # heading starts a slide and - lines are its bullets", in.Path)
		}
		b, err := officepkg.PPTX(in.Title, in.Text)
		return b, fmt.Sprintf("slides, %d of them", len(officepkg.Slides(in.Title, in.Text))), err
	case ".xlsx":
		sheets, err := parseSheets(in)
		if err != nil {
			return nil, "", err
		}
		rows := 0
		for _, sh := range sheets {
			rows += len(sh.Rows)
		}
		b, err := officepkg.XLSX(in.Title, sheets)
		return b, fmt.Sprintf("spreadsheet, %d sheet(s), %d rows; a cell starting = is a formula", len(sheets), rows), err
	}
	return nil, "", fmt.Errorf("document_make makes .docx, .xlsx, .pptx or .pdf; %s is none of those (plain text and .csv are file_write)", in.Path)
}

// parseSheets takes sheets as JSON — [{"name":"Costs","rows":[[...]]}]
// or bare rows [[...]] for one sheet — or, with no sheets, the first
// markdown table in text.
func parseSheets(in mediaInput) ([]officepkg.Sheet, error) {
	if strings.TrimSpace(in.Sheets) == "" {
		for _, b := range officepkg.Parse(in.Text) {
			if b.Kind == "table" && len(b.Rows) > 0 {
				rows := make([][]any, len(b.Rows))
				for i, r := range b.Rows {
					for _, c := range r {
						rows[i] = append(rows[i], officepkg.Plain(c))
					}
				}
				return []officepkg.Sheet{{Name: in.Title, Rows: rows}}, nil
			}
		}
		return nil, fmt.Errorf(`document_make %s needs sheets: JSON like [{"name":"Costs","rows":[["item","cost"],["rent",1250]]}] or bare rows [["item","cost"]]`, in.Path)
	}
	dec := json.NewDecoder(strings.NewReader(in.Sheets))
	dec.UseNumber()
	var named []struct {
		Name string  `json:"name"`
		Rows [][]any `json:"rows"`
	}
	if err := dec.Decode(&named); err == nil && len(named) > 0 && named[0].Rows != nil {
		sheets := make([]officepkg.Sheet, len(named))
		for i, n := range named {
			sheets[i] = officepkg.Sheet{Name: n.Name, Rows: n.Rows}
		}
		return sheets, nil
	}
	dec = json.NewDecoder(strings.NewReader(in.Sheets))
	dec.UseNumber()
	var rows [][]any
	if err := dec.Decode(&rows); err != nil || len(rows) == 0 {
		return nil, fmt.Errorf(`sheets is not JSON rows: give [{"name":"Costs","rows":[[...]]}] or bare rows [[...]], cells as strings, numbers, true/false or null`)
	}
	return []officepkg.Sheet{{Name: in.Title, Rows: rows}}, nil
}

const maxDocumentRead = 25 << 20

// readDocument is document_read: a workspace PDF, office file or
// picture read the way an attachment is — in the jail, by its bytes,
// OCR where the machine has tesseract — with the reader's own note
// when a piece is missing.
func (s *Server) readDocument(ctx context.Context, work string, req Request, rel string) (string, error) {
	rel = path.Clean(filepath.ToSlash(strings.TrimSpace(rel)))
	switch strings.ToLower(path.Ext(rel)) {
	case ".mp3", ".wav", ".m4a", ".ogg", ".opus", ".flac", ".mp4", ".mov", ".webm":
		return "", fmt.Errorf("%s is sound or video; transcribe reads the words in it (locally, where whisper.cpp and a model are on this machine)", rel)
	}
	abs, err := s.filePath(work, req, rel)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("%s: %w (file_list shows what is here)", rel, err)
	}
	if fi.IsDir() {
		return "", fmt.Errorf("%s is a folder; name a file in it", rel)
	}
	if fi.Size() > maxDocumentRead {
		return "", fmt.Errorf("%s is %d MB; document_read reads at most %d MB", rel, fi.Size()>>20, maxDocumentRead>>20)
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	// Plain text needs no jail: it is only bytes, checked the same
	// way the reader checks them. Documents and pictures, which a
	// hostile file can weaponise, still go through the jail below.
	head := b[:min(len(b), 1024)]
	kind := bytes.Contains(head, []byte("%PDF-")) || bytes.HasPrefix(head, []byte("PK\x03\x04")) ||
		bytes.HasPrefix(head, []byte("\xd0\xcf\x11\xe0")) || bytes.HasPrefix(head, []byte("\x89PNG")) ||
		bytes.HasPrefix(head, []byte("\xff\xd8\xff")) || bytes.HasPrefix(head, []byte("GIF8"))
	if !kind {
		if text, plain := asPlain(b); plain || text != "" {
			if plain {
				text = string(b)
			}
			if len(text) > 100_000 {
				text = text[:100_000] + "\n[only the first 100000 bytes; file_read pages the rest]"
			}
			return text, nil
		}
	}
	dir := filepath.Join(s.state, "given")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(dir, "read-")
	if err != nil {
		return "", err
	}
	defer removeAll(tmp)
	src := filepath.Join(tmp, "file")
	if err := os.WriteFile(src, b, 0o600); err != nil {
		return "", err
	}
	got, err := s.readGiven(ctx, tmp, src)
	if err != nil {
		return "", fmt.Errorf("%s could not be read here: %w", rel, err)
	}
	if got.Plain {
		text := string(b)
		if len(text) > 100_000 {
			text = text[:100_000] + "\n[only the first 100000 bytes; file_read pages the rest]"
		}
		return text, nil
	}
	if got.Text == "" {
		note := got.Note
		if note == "" {
			note = "no text was found in it"
		}
		return "", fmt.Errorf("%s: %s", rel, note)
	}
	if got.Note != "" {
		return "[" + got.Note + "]\n" + got.Text, nil
	}
	return got.Text, nil
}

// editImage is image_edit: resize to fit, crop square, convert
// between PNG/JPEG/GIF, EXIF upright first. Pure Go, so it works in
// the jail and trusted alike.
func (s *Server) editImage(work string, req Request, in mediaInput) ([]byte, string, error) {
	rel := path.Clean(filepath.ToSlash(strings.TrimSpace(in.Path)))
	out := path.Clean(filepath.ToSlash(strings.TrimSpace(in.Out)))
	if out == "." || out == "" {
		return nil, "", fmt.Errorf("image_edit needs out: where the edited picture goes, ending .png, .jpg or .gif")
	}
	abs, err := s.filePath(work, req, rel)
	if err != nil {
		return nil, "", err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w (file_list shows what is here)", rel, err)
	}
	if len(b) > maxDocumentRead {
		return nil, "", fmt.Errorf("%s is over %d MB", rel, maxDocumentRead>>20)
	}
	img, format, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, "", fmt.Errorf("%s is not a PNG, JPEG or GIF picture this can edit (%v); document_read reads the words in one", rel, err)
	}
	if format == "jpeg" {
		img = upright(img, turned(b))
	}
	bounds := img.Bounds()
	if bounds.Dx()*bounds.Dy() > 40_000_000 {
		return nil, "", fmt.Errorf("%s is %dx%d; image_edit takes at most 40 megapixels", rel, bounds.Dx(), bounds.Dy())
	}
	if in.Crop != "" && in.Crop != "square" {
		return nil, "", fmt.Errorf("crop is \"square\" or left out, not %q", in.Crop)
	}
	if in.Crop == "square" {
		side := min(bounds.Dx(), bounds.Dy())
		x0 := bounds.Min.X + (bounds.Dx()-side)/2
		y0 := bounds.Min.Y + (bounds.Dy()-side)/2
		img = cropImage(img, image.Rect(x0, y0, x0+side, y0+side))
		bounds = img.Bounds()
	}
	if in.Width < 0 || in.Height < 0 || in.Width > 8192 || in.Height > 8192 {
		return nil, "", fmt.Errorf("width and height are at most 8192")
	}
	w, h := bounds.Dx(), bounds.Dy()
	if in.Width > 0 || in.Height > 0 {
		scale := 1.0
		if in.Width > 0 {
			scale = min(scale, float64(in.Width)/float64(w))
		}
		if in.Height > 0 {
			scale = min(scale, float64(in.Height)/float64(h))
		}
		// One side named alone is a target size, up or down; a box
		// (both named) only shrinks to fit.
		if (in.Width > 0) != (in.Height > 0) {
			if in.Width > 0 {
				scale = float64(in.Width) / float64(w)
			} else {
				scale = float64(in.Height) / float64(h)
			}
		}
		nw, nh := max(1, int(float64(w)*scale+0.5)), max(1, int(float64(h)*scale+0.5))
		if nw != w || nh != h {
			img = resizeImage(img, nw, nh)
			w, h = nw, nh
		}
	}
	var buf bytes.Buffer
	quality := in.Quality
	if quality <= 0 || quality > 100 {
		quality = 88
	}
	switch strings.ToLower(path.Ext(out)) {
	case ".png":
		err = png.Encode(&buf, img)
	case ".jpg", ".jpeg":
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	case ".gif":
		err = gif.Encode(&buf, img, nil)
	default:
		return nil, "", fmt.Errorf("image_edit writes .png, .jpg or .gif; %s is none of those", out)
	}
	if err != nil {
		return nil, "", err
	}
	return buf.Bytes(), fmt.Sprintf("picture %dx%d", w, h), nil
}

func cropImage(img image.Image, r image.Rectangle) image.Image {
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		for x := 0; x < r.Dx(); x++ {
			out.Set(x, y, img.At(r.Min.X+x, r.Min.Y+y))
		}
	}
	return out
}

// resizeImage is bilinear: good enough for a deliverable picture, no
// dependency for a fancier filter.
func resizeImage(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := float64(b.Min.Y) + (float64(y)+0.5)*float64(b.Dy())/float64(h) - 0.5
		y0 := int(sy)
		fy := sy - float64(y0)
		if y0 < b.Min.Y {
			y0, fy = b.Min.Y, 0
		}
		if y0 > b.Max.Y-2 {
			y0, fy = max(b.Min.Y, b.Max.Y-2), 1
			if b.Dy() == 1 {
				fy = 0
			}
		}
		for x := 0; x < w; x++ {
			sx := float64(b.Min.X) + (float64(x)+0.5)*float64(b.Dx())/float64(w) - 0.5
			x0 := int(sx)
			fx := sx - float64(x0)
			if x0 < b.Min.X {
				x0, fx = b.Min.X, 0
			}
			if x0 > b.Max.X-2 {
				x0, fx = max(b.Min.X, b.Max.X-2), 1
				if b.Dx() == 1 {
					fx = 0
				}
			}
			x1, y1 := min(x0+1, b.Max.X-1), min(y0+1, b.Max.Y-1)
			var c [4]float64
			for i, p := range []struct {
				px, py int
				w      float64
			}{{x0, y0, (1 - fx) * (1 - fy)}, {x1, y0, fx * (1 - fy)}, {x0, y1, (1 - fx) * fy}, {x1, y1, fx * fy}} {
				_ = i
				r, g, bl, a := img.At(p.px, p.py).RGBA()
				c[0] += float64(r>>8) * p.w
				c[1] += float64(g>>8) * p.w
				c[2] += float64(bl>>8) * p.w
				c[3] += float64(a>>8) * p.w
			}
			out.SetRGBA(x, y, color.RGBA{uint8(c[0] + 0.5), uint8(c[1] + 0.5), uint8(c[2] + 0.5), uint8(c[3] + 0.5)})
		}
	}
	return out
}

// --- transcribe and speak: local programs, through the shell paths ---

var (
	langRE  = regexp.MustCompile(`^[a-z]{2,3}$`)
	voiceRE = regexp.MustCompile(`^[A-Za-z0-9_+-]+$`)
)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// mediaShell turns transcribe/speak into the shell command that does
// it on this machine, or the plain reason it cannot be done here.
// The command then runs exactly as shell would: trusted on the
// machine, or shut in the jail with writes only in scope.
func (s *Server) mediaShell(work string, req Request) (string, error) {
	var in mediaInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return "", err
	}
	if req.Tool == "transcribe" {
		return s.transcribeCommand(work, req, in)
	}
	return s.speakCommand(work, req, in)
}

func (s *Server) transcribeCommand(work string, req Request, in mediaInput) (string, error) {
	rel := path.Clean(filepath.ToSlash(strings.TrimSpace(in.Path)))
	if rel == "." || rel == "" {
		return "", fmt.Errorf("transcribe needs path: the sound file in the workspace")
	}
	if _, err := s.filePath(work, req, rel); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(work, filepath.FromSlash(rel))); err != nil {
		return "", fmt.Errorf("%s: %w (file_list shows what is here)", rel, err)
	}
	lang := strings.ToLower(strings.TrimSpace(in.Lang))
	if lang != "" && !langRE.MatchString(lang) {
		return "", fmt.Errorf("lang is a code like en or es, or left out to detect")
	}
	if lang == "" {
		lang = "auto"
	}
	bin := ""
	for _, name := range []string{"whisper-cli", "whisper-cpp"} {
		if p, err := exec.LookPath(name); err == nil {
			bin = p
			break
		}
	}
	if bin == "" {
		return "", fmt.Errorf("transcription is not available on this machine: no whisper.cpp program (whisper-cli) is installed, and Zmora does not download models or send sound to a service. Whoever runs this machine can install whisper.cpp and put a ggml model in models/ in the workspace; the words in a picture or PDF need no such thing — document_read has them")
	}
	model, why := s.findModel(work, req, "ZMORA_WHISPER_MODEL", []string{"models/ggml-*.bin", "whisper/ggml-*.bin", "ggml-*.bin"})
	if model == "" {
		return "", fmt.Errorf("transcription is not available on this machine: whisper.cpp is installed but %s. Put a ggml model file (such as ggml-base.en.bin from whisper.cpp) in models/ in the workspace, or set ZMORA_WHISPER_MODEL; Zmora does not download one itself", why)
	}
	ffmpeg, _ := exec.LookPath("ffmpeg")
	isWAV := strings.HasSuffix(strings.ToLower(rel), ".wav")
	if !isWAV && ffmpeg == "" {
		return "", fmt.Errorf("%s is not a .wav and ffmpeg is not installed to convert it; a 16 kHz mono .wav transcribes as it stands", rel)
	}
	var b strings.Builder
	b.WriteString(`tmp=$(mktemp -d) || exit 1; trap 'rm -rf "$tmp"' EXIT; `)
	src := shellQuote(rel)
	if ffmpeg != "" {
		fmt.Fprintf(&b, `ffmpeg -nostdin -v error -y -i %s -ar 16000 -ac 1 "$tmp/in.wav" || exit 1; `, src)
		src = `"$tmp/in.wav"`
	}
	fmt.Fprintf(&b, `%s -m %s -f %s -l %s -nt -np -otxt -of "$tmp/out" >/dev/null 2>"$tmp/err" || { cat "$tmp/err" >&2; exit 1; }; cat "$tmp/out.txt"`,
		shellQuote(bin), shellQuote(model), src, lang)
	return b.String(), nil
}

func (s *Server) speakCommand(work string, req Request, in mediaInput) (string, error) {
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return "", fmt.Errorf("speak needs text: what to say")
	}
	if len(text) > 5000 {
		return "", fmt.Errorf("speak takes at most 5000 characters at a time; split it")
	}
	out := path.Clean(filepath.ToSlash(strings.TrimSpace(in.Out)))
	if out == "." || out == "" {
		out = "spoken.wav"
	}
	if filepath.IsAbs(out) || !filepath.IsLocal(out) {
		return "", fmt.Errorf("%s is outside the workspace; speak writes a workspace file", out)
	}
	if in.Voice != "" && !voiceRE.MatchString(in.Voice) {
		return "", fmt.Errorf("voice is a name like en or en-us, or left out")
	}
	rate := in.Rate
	if rate != 0 && (rate < 80 || rate > 400) {
		return "", fmt.Errorf("rate is words a minute, 80 to 400, or left out")
	}
	mkdir := ""
	if dir := path.Dir(out); dir != "." {
		mkdir = "mkdir -p " + shellQuote(dir) + " && "
	}
	done := func(engine string) string {
		return " && echo " + shellQuote(fmt.Sprintf("spoke %d characters to %s with %s, locally, no key", len(text), out, engine))
	}
	// Piper first: a real voice, where one is on the machine.
	if bin, err := exec.LookPath("piper"); err == nil {
		if voice, _ := s.findModel(work, req, "ZMORA_PIPER_VOICE", []string{"models/*.onnx", "voices/*.onnx", "*.onnx"}); voice != "" {
			if !strings.HasSuffix(strings.ToLower(out), ".wav") {
				return "", fmt.Errorf("speak writes a .wav; name out ending .wav")
			}
			return mkdir + fmt.Sprintf("printf %%s %s | %s --model %s --output_file %s",
				shellQuote(text), shellQuote(bin), shellQuote(voice), shellQuote(out)) + done("piper"), nil
		}
	}
	for _, name := range []string{"espeak-ng", "espeak"} {
		if bin, err := exec.LookPath(name); err == nil {
			if !strings.HasSuffix(strings.ToLower(out), ".wav") {
				return "", fmt.Errorf("speak writes a .wav; name out ending .wav")
			}
			cmd := mkdir + shellQuote(bin) + " -w " + shellQuote(out)
			if in.Voice != "" {
				cmd += " -v " + shellQuote(in.Voice)
			}
			if rate != 0 {
				cmd += fmt.Sprintf(" -s %d", rate)
			}
			return cmd + " -- " + shellQuote(text) + done(name), nil
		}
	}
	if bin, err := exec.LookPath("say"); err == nil {
		if !strings.HasSuffix(strings.ToLower(out), ".aiff") {
			return "", fmt.Errorf("on this machine speak uses say, which writes .aiff; name out ending .aiff")
		}
		cmd := mkdir + shellQuote(bin) + " -o " + shellQuote(out)
		if rate != 0 {
			cmd += fmt.Sprintf(" -r %d", rate)
		}
		return cmd + " -- " + shellQuote(text) + done("say"), nil
	}
	return "", fmt.Errorf("speech is not available on this machine: no piper voice, espeak-ng or say is installed, and Zmora does not send text to a service to be spoken. The installer puts espeak-ng on a fresh machine; a piper voice (.onnx) in models/ in the workspace sounds far better. In the chat itself, the speaker button reads a reply aloud with the browser's own voice")
}

// findModel finds a model file for a local program: the environment
// variable first, then the workspace places. In the jail only the
// workspace is there, so a model elsewhere is named as unreachable
// rather than failing inside.
func (s *Server) findModel(work string, req Request, env string, patterns []string) (string, string) {
	if v := strings.TrimSpace(os.Getenv(env)); v != "" {
		if filepath.IsAbs(v) {
			if _, err := os.Stat(v); err != nil {
				return "", fmt.Sprintf("%s names %s, which is not there", env, v)
			}
			if !req.Trusted {
				if rel, err := filepath.Rel(work, v); err == nil && filepath.IsLocal(rel) {
					return rel, ""
				}
				return "", fmt.Sprintf("the model %s names is outside the workspace, where a sandboxed task cannot reach it", env)
			}
			return v, ""
		}
		if _, err := os.Stat(filepath.Join(work, filepath.FromSlash(v))); err == nil {
			return v, ""
		}
		return "", fmt.Sprintf("%s names %s, which is not in the workspace", env, v)
	}
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(filepath.Join(work, filepath.FromSlash(pattern)))
		for _, m := range matches {
			if fi, err := os.Stat(m); err == nil && !fi.IsDir() && fi.Size() > 0 {
				rel, _ := filepath.Rel(work, m)
				return filepath.ToSlash(rel), ""
			}
		}
	}
	return "", "no model file is in models/ in the workspace"
}
