package hand

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func mediaCall(t *testing.T, s *Server, work string, req Request, in mediaInput) (string, result) {
	t.Helper()
	b, _ := json.Marshal(in)
	req.Input = b
	run, _, err := s.mediaTool(work, req)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	res := run(context.Background(), &out, func() bool { return false })
	return out.String(), res
}

const mediaMD = "# Report\n\nSales **grew**.\n\n| Item | Cost |\n|---|---|\n| Rent | 1250 |\n\n- one\n- two\n"

func TestDocumentMakeAndReadBack(t *testing.T) {
	work := t.TempDir()
	s := &Server{work: work, state: t.TempDir()}
	trusted := Request{Tool: "document_make", Trusted: true}
	for _, name := range []string{"out/report.docx", "out/report.pdf", "out/deck.pptx"} {
		out, res := mediaCall(t, s, work, trusted, mediaInput{Path: name, Text: mediaMD})
		if res.code != 0 || !strings.Contains(out, "created "+name) {
			t.Fatalf("%s = %q %+v", name, out, res)
		}
	}
	out, res := mediaCall(t, s, work, trusted, mediaInput{Path: "out/costs.xlsx",
		Sheets: `[{"name":"Costs","rows":[["item","cost"],["rent",1250],["total","=SUM(B2:B2)"]]}]`})
	if res.code != 0 || !strings.Contains(out, "spreadsheet") {
		t.Fatalf("xlsx = %q %+v", out, res)
	}
	// The attachment reader reads back what document_make made.
	for name, want := range map[string]string{
		"out/report.docx": "Sales grew",
		"out/costs.xlsx":  "rent",
		"out/deck.pptx":   "Report",
	} {
		var buf bytes.Buffer
		if code := readFile(filepath.Join(work, name), &buf); code != 0 || !strings.Contains(buf.String(), want) {
			t.Errorf("read back %s: code %d, %q", name, code, buf.String())
		}
	}
	// Bad shapes are refused with the fix named.
	for _, in := range []mediaInput{
		{Path: "x.txt", Text: "hi"},
		{Path: "x.docx"},
		{Path: "x.xlsx", Sheets: "not json"},
	} {
		if _, res := mediaCall(t, s, work, trusted, in); res.code == 0 || res.err == "" {
			t.Errorf("%+v accepted: %+v", in, res)
		}
	}
	// A jailed task writes only in scope, as with file_write.
	jailed := Request{Tool: "document_make", Sandboxed: true, Write: []string{"made"}}
	if _, res := mediaCall(t, s, work, jailed, mediaInput{Path: "elsewhere.docx", Text: mediaMD}); res.code == 0 {
		t.Error("jailed document_make wrote outside scope")
	}
	if _, res := mediaCall(t, s, work, jailed, mediaInput{Path: "made/ok.docx", Text: mediaMD}); res.code != 0 {
		t.Errorf("jailed document_make in scope refused: %+v", res)
	}
}

func TestDocumentReadPlainAndAudio(t *testing.T) {
	work := t.TempDir()
	s := &Server{work: work, state: t.TempDir()}
	os.WriteFile(filepath.Join(work, "notes.txt"), []byte("plain words\n"), 0o644)
	os.WriteFile(filepath.Join(work, "voice.mp3"), []byte("not really"), 0o644)
	req := Request{Tool: "document_read", Trusted: true}
	out, res := mediaCall(t, s, work, req, mediaInput{Path: "notes.txt"})
	if res.code != 0 || !strings.Contains(out, "plain words") {
		t.Fatalf("plain = %q %+v", out, res)
	}
	if _, res := mediaCall(t, s, work, req, mediaInput{Path: "voice.mp3"}); res.code == 0 || !strings.Contains(res.err, "transcribe") {
		t.Fatalf("audio = %+v", res)
	}
	if _, res := mediaCall(t, s, work, req, mediaInput{Path: "../secret.pdf"}); res.code == 0 {
		t.Fatal("escape not refused")
	}
}

func TestImageEdit(t *testing.T) {
	work := t.TempDir()
	s := &Server{work: work, state: t.TempDir()}
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	f, _ := os.Create(filepath.Join(work, "pic.png"))
	png.Encode(f, img)
	f.Close()
	trusted := Request{Tool: "image_edit", Trusted: true}
	out, res := mediaCall(t, s, work, trusted, mediaInput{Path: "pic.png", Out: "small.jpg", Width: 50})
	if res.code != 0 || !strings.Contains(out, "50x25") {
		t.Fatalf("resize = %q %+v", out, res)
	}
	b, _ := os.ReadFile(filepath.Join(work, "small.jpg"))
	got, format, err := image.Decode(bytes.NewReader(b))
	if err != nil || format != "jpeg" || got.Bounds().Dx() != 50 || got.Bounds().Dy() != 25 {
		t.Fatalf("small.jpg = %v %s %v", got.Bounds(), format, err)
	}
	out, res = mediaCall(t, s, work, trusted, mediaInput{Path: "pic.png", Out: "sq.png", Crop: "square", Width: 40, Height: 40})
	if res.code != 0 || !strings.Contains(out, "40x40") {
		t.Fatalf("crop = %q %+v", out, res)
	}
	if _, res := mediaCall(t, s, work, trusted, mediaInput{Path: "pic.png", Out: "x.bmp"}); res.code == 0 {
		t.Error("bmp accepted")
	}
}

func TestVoiceUnavailableAndFakePrograms(t *testing.T) {
	work := t.TempDir()
	s := &Server{work: work, state: t.TempDir()}
	// A real, silent 16 kHz wav, so a real ffmpeg converts it happily.
	wav := []byte("RIFF")
	data := make([]byte, 32000)
	wav = append(wav, 36+byte(len(data)), 0, 0, 0)
	wav = append(wav, []byte("WAVEfmt ")...)
	wav = append(wav, 16, 0, 0, 0, 1, 0, 1, 0, 0x80, 0x3e, 0, 0, 0, 0x7d, 0, 0, 2, 0, 16, 0)
	wav = append(wav, []byte("data")...)
	n := len(data)
	wav = append(wav, byte(n), byte(n>>8), byte(n>>16), byte(n>>24))
	wav = append(wav, data...)
	os.WriteFile(filepath.Join(work, "voice.wav"), wav, 0o644)
	trusted := Request{Tool: "transcribe", Trusted: true}

	// Nothing installed: a plain unavailable, naming the missing piece.
	t.Setenv("PATH", t.TempDir())
	t.Setenv("ZMORA_WHISPER_MODEL", "")
	t.Setenv("ZMORA_PIPER_VOICE", "")
	b, _ := json.Marshal(mediaInput{Path: "voice.wav"})
	trusted.Input = b
	if _, err := s.mediaShell(work, trusted); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("transcribe unavailable = %v", err)
	}
	b, _ = json.Marshal(mediaInput{Text: "hello", Out: "hi.wav"})
	speak := Request{Tool: "speak", Trusted: true, Input: b}
	if _, err := s.mediaShell(work, speak); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Fatalf("speak unavailable = %v", err)
	}

	// Fake local programs: the command is built, quoted, and runs.
	bin := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("whisper-cli", `while [ $# -gt 0 ]; do case "$1" in -of) out="$2";; esac; shift; done; printf 'hello from the recording\n' > "$out.txt"`+"\n")
	write("espeak-ng", `while [ $# -gt 0 ]; do case "$1" in -w) out="$2";; esac; shift; done; printf 'RIFFfake' > "$out"`+"\n")
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	os.MkdirAll(filepath.Join(work, "models"), 0o755)
	os.WriteFile(filepath.Join(work, "models", "ggml-base.en.bin"), []byte("model"), 0o644)

	cmd, err := s.mediaShell(work, trusted)
	if err != nil {
		t.Fatal(err)
	}
	run := exec.Command("/bin/sh", "-c", cmd)
	run.Dir = work
	out, err := run.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "hello from the recording") {
		t.Fatalf("transcribe run = %q %v (%s)", out, err, cmd)
	}

	// Speech text with shell shapes in it stays text.
	b, _ = json.Marshal(mediaInput{Text: `hi'; rm -rf x; echo '`, Out: "hi.wav"})
	speak.Input = b
	cmd, err = s.mediaShell(work, speak)
	if err != nil {
		t.Fatal(err)
	}
	run = exec.Command("/bin/sh", "-c", cmd)
	run.Dir = work
	out, err = run.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "spoke") {
		t.Fatalf("speak run = %q %v (%s)", out, err, cmd)
	}
	if _, err := os.Stat(filepath.Join(work, "hi.wav")); err != nil {
		t.Fatal("hi.wav not written")
	}
}
