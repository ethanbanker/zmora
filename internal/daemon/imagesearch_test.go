package daemon

import (
	"context"
	"os"
	"strings"
	"testing"

	"zmora/internal/core"
)

func TestProseGallery(t *testing.T) {
	got := string(uiProse("Here you go:\n\n```gallery\ndogs | 2 pictures\nA dog | https://example.com/t1.jpg | https://example.com/f1.jpg | https://example.com/page1 | Ann · CC BY via Openverse\nB dog | https://example.com/t2.jpg | https://example.com/f2.jpg | https://example.com/page2 | Bob · CC0 via Wikimedia Commons\n```"))
	for _, want := range []string{"pv-gallery", "pv-grid", "dogs · 2 pictures", "data-full=", "/preview/image?u=", "Ann · CC BY via Openverse", "example.com/page2"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	// A private address anywhere refuses the whole block to plain text.
	bad := string(uiProse("```gallery\ndogs | 1 pictures\nA | http://192.168.0.0/t.jpg | http://192.168.0.0/f.jpg | http://192.168.0.0/p | x\n```"))
	if strings.Contains(bad, "pv-gallery") {
		t.Error("private gallery rendered")
	}
}

func TestProseGroupsImagesAndLinks(t *testing.T) {
	got := string(uiProse("![a](https://example.com/a.png)\n![b](https://example.com/b.png)\n![c](https://example.com/c.png)"))
	if !strings.Contains(got, "pv-gallery") || strings.Count(got, `class="pv-shot"`) != 3 {
		t.Errorf("consecutive images did not collapse to a gallery: %s", got)
	}
	links := string(uiProse("https://example.com/one\nhttps://example.com/two"))
	if !strings.Contains(links, "pv-links") || strings.Count(links, "data-preview=") != 2 {
		t.Errorf("consecutive links did not group: %s", links)
	}
	one := string(uiProse("![a](https://example.com/a.png)"))
	if strings.Contains(one, "pv-gallery") || !strings.Contains(one, "pv-img") {
		t.Errorf("single image should stay a figure: %s", one)
	}
}

func TestImageSafeDefault(t *testing.T) {
	chat := core.Task{Spec: core.Spec{Chat: true}}
	if got := imageSafe(chat, ""); got != "moderate" {
		t.Errorf("plain chat safe = %q, want moderate", got)
	}
	locked := core.Task{Spec: core.Spec{Chat: true, LockedProvider: "local", LockedModel: "qwen4-caldera"}}
	if got := imageSafe(locked, ""); got != "off" {
		t.Errorf("locked chat safe = %q, want off (owner's unrestricted choice)", got)
	}
	if got := imageSafe(locked, "strict"); got != "strict" {
		t.Errorf("explicit safe = %q, want strict", got)
	}
	if got := imageSafe(chat, "off"); got != "off" {
		t.Errorf("explicit off = %q, want off", got)
	}
}

func TestImageSearchToolProblem(t *testing.T) {
	helper := core.Task{Tier: core.TierHelpers, Spec: core.Spec{ParentID: "p", Capabilities: []string{"read"}}}
	if core.ToolProblem(helper, "image_search") == "" {
		t.Error("helper without external-read got image_search")
	}
	helper.Spec.Capabilities = append(helper.Spec.Capabilities, "external-read")
	if p := core.ToolProblem(helper, "image_search"); p != "" {
		t.Errorf("helper with external-read refused: %s", p)
	}
}

// Live: ZMORA_LIVE_IMAGE_TEST=1 go test ./internal/daemon/ -run TestImageSearchLive
func TestImageSearchLiveDogs(t *testing.T) {
	if os.Getenv("ZMORA_LIVE_IMAGE_TEST") == "" {
		t.Skip("live image search off")
	}
	e := &Engine{}
	out, err := e.imageSearchTool(context.Background(), core.Task{Spec: core.Spec{Chat: true}}, "dogs", 8, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(out)
	if !strings.Contains(out, "```gallery") || strings.Count(out, "https://") < 8 {
		t.Fatalf("thin gallery: %s", out)
	}
	if got := string(uiProse(out[strings.Index(out, "```gallery"):])); !strings.Contains(got, "pv-gallery") {
		t.Fatalf("live gallery does not render: %s", got)
	}
}

// Broken tiles are dropped and backfilled from the candidate pool
// before the gallery reaches the person (dog gallery, Jan 1 2027).
func TestVerifyImagesBackfillsBroken(t *testing.T) {
	old := verifyImage
	defer func() { verifyImage = old }()
	verifyImage = func(ctx context.Context, raw string) bool {
		return !strings.Contains(raw, "broken")
	}
	cands := []imageResult{
		{Title: "a", Thumb: "https://x/broken1.jpg", Full: "https://x/broken1.jpg"},
		{Title: "b", Thumb: "https://x/ok1.jpg", Full: "https://x/brokenfull.jpg"},
		{Title: "c", Thumb: "https://x/broken2.jpg", Full: "https://x/ok2.jpg"},
		{Title: "d", Thumb: "https://x/ok3.jpg", Full: "https://x/ok3.jpg"},
		{Title: "e", Thumb: "https://x/ok4.jpg", Full: "https://x/ok4.jpg"},
	}
	kept, dropped := verifyImages(context.Background(), cands, 3)
	if len(kept) != 3 || dropped != 1 {
		t.Fatalf("kept %d dropped %d: %+v", len(kept), dropped, kept)
	}
	for _, r := range kept {
		if strings.Contains(r.Thumb, "broken") || strings.Contains(r.Full, "broken") {
			t.Errorf("broken tile kept: %+v", r)
		}
	}
	if kept[0].Full != kept[0].Thumb {
		t.Errorf("broken full not replaced by verified thumb: %+v", kept[0])
	}
}
