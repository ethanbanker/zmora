package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"zmora/internal/core"
)

const sitePage = `<!doctype html><html><head><title>Board</title></head><body><div id="n"></div><script>fetch(window.__ZMORA_SITE__.dataUrl).then(r=>r.json()).then(d=>n.textContent=d.count)</script></body></html>`

func siteGet(s *web, who, path string) (int, http.Header, string) {
	r := httptest.NewRequest("GET", path, nil)
	if who != "" {
		p, _ := s.e.cfg.Settings.Config().Person(who)
		r = r.WithContext(context.WithValue(r.Context(), viewerKey{}, p))
	}
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	return w.Code, w.Header(), w.Body.String()
}

var dataURLRE = regexp.MustCompile(`"dataUrl":"data\.json\?t=([a-f0-9]+)"`)

// Publish, republish, refresh data, unpublish: the whole life of a site,
// with per-person isolation at every step.
func TestSitesLifeAndIsolation(t *testing.T) {
	e, _ := platformEngine(t)
	s := platformWeb(e)
	ada := core.Task{Profile: "ada"}

	out, err := e.siteTool(ada, "site_publish", "board", "Ada board", sitePage, `{"count":1}`)
	if err != nil || !strings.Contains(out, "published /sites/board (version 1)") {
		t.Fatalf("publish: %q %v", out, err)
	}
	// Ben may not see ada's site, by page, data or list.
	if code, _, body := siteGet(s, "ben", "/sites/board"); code != 404 || strings.Contains(body, "Ada board") {
		t.Fatalf("ben opened ada's site: %d %s", code, body)
	}
	if code, _, _ := siteGet(s, "ben", "/sites/board/data.json"); code != 404 {
		t.Fatalf("ben read ada's data: %d", code)
	}
	if code, body := asPerson(s, "ben", "GET", "/sites", nil, ""); code != 200 || strings.Contains(body, "Ada board") {
		t.Fatalf("ben's list leaks ada's site: %d", code)
	}
	// Ada opens hers: sandboxed as a stranger, handed its data address.
	code, hdr, body := siteGet(s, "ada", "/sites/board")
	if code != 200 || !strings.Contains(body, "__ZMORA_SITE__") {
		t.Fatalf("ada site: %d %s", code, body)
	}
	if csp := hdr.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox allow-scripts") ||
		strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "connect-src 'self'") ||
		!strings.Contains(csp, "default-src 'none'") {
		t.Fatalf("site policy: %s", csp)
	}
	m := dataURLRE.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no data address handed to the page: %s", body)
	}
	token := m[1]
	// The polling page carries no cookie; the token alone opens the data.
	r := httptest.NewRequest("GET", "/sites/board/data.json?t="+token, nil)
	w := httptest.NewRecorder()
	if !s.serveSiteDataByToken(w, r) || w.Code != 200 || !strings.Contains(w.Body.String(), `"count":1`) {
		t.Fatalf("token data: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Fatal("opaque origin cannot read its data")
	}
	// A wrong token falls through to the sign-in gate, saying nothing.
	r = httptest.NewRequest("GET", "/sites/board/data.json?t=00000000000000000000000000000000", nil)
	if s.serveSiteDataByToken(httptest.NewRecorder(), r) {
		t.Fatal("wrong token opened data")
	}
	// Signed-in data read works too.
	if code, _, body := siteGet(s, "ada", "/sites/board/data.json"); code != 200 || !strings.Contains(body, `"count":1`) {
		t.Fatalf("ada data: %d %s", code, body)
	}

	// Refresh: data only, page and version untouched.
	if _, err := e.siteTool(ada, "site_data", "board", "", "", `{"count":2}`); err != nil {
		t.Fatal(err)
	}
	if _, _, body := siteGet(s, "ada", "/sites/board/data.json"); !strings.Contains(body, `"count":2`) {
		t.Fatalf("data not refreshed: %s", body)
	}
	if got := e.SitesOf("ada"); len(got) != 1 || got[0].Version != 1 || got[0].DataUpdated.IsZero() {
		t.Fatalf("after data refresh: %+v", got)
	}

	// Ben publishes the same name: his own site, ada's untouched. Ada the
	// owner still opens hers first.
	if _, _, err := e.PublishSite("ben", "board", "Ben board", sitePage, `{"count":9}`); err != nil {
		t.Fatal(err)
	}
	if _, _, body := siteGet(s, "ben", "/sites/board/data.json"); !strings.Contains(body, `"count":9`) {
		t.Fatalf("ben's own board: %s", body)
	}
	if _, _, body := siteGet(s, "ada", "/sites/board/data.json"); !strings.Contains(body, `"count":2`) {
		t.Fatalf("ada's board after ben's: %s", body)
	}

	// Republish replaces the page, keeps the data, rotates the token.
	out, err = e.siteTool(ada, "site_publish", "board", "Ada board v2", strings.Replace(sitePage, "Board", "Board2", 1), "")
	if err != nil || !strings.Contains(out, "republished /sites/board (version 2)") {
		t.Fatalf("republish: %q %v", out, err)
	}
	_, _, body = siteGet(s, "ada", "/sites/board")
	m2 := dataURLRE.FindStringSubmatch(body)
	if m2 == nil || m2[1] == token {
		t.Fatal("token did not rotate on republish")
	}
	r = httptest.NewRequest("GET", "/sites/board/data.json?t="+token, nil)
	if s.serveSiteDataByToken(httptest.NewRecorder(), r) {
		t.Fatal("old token still opens data after republish")
	}
	if _, _, body := siteGet(s, "ada", "/sites/board/data.json"); !strings.Contains(body, `"count":2`) {
		t.Fatalf("republish without data dropped it: %s", body)
	}
	// The list page shows ada both boards (owner), ben only his, and no token.
	if _, body := asPerson(s, "ada", "GET", "/sites", nil, ""); !strings.Contains(body, "Ada board v2") ||
		!strings.Contains(body, "Ben board") || strings.Contains(body, m2[1]) {
		t.Fatalf("ada list: %s", body)
	}
	if out, err := e.siteTool(ada, "site_list", "", "", "", ""); err != nil || !strings.Contains(out, "/sites/board") {
		t.Fatalf("site_list: %q %v", out, err)
	}

	// Unpublish: gone for ada, ben's same-named site still stands, and
	// ada the owner now reaches ben's.
	if _, err := e.siteTool(ada, "site_unpublish", "board", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, _, body := siteGet(s, "ada", "/sites/board/data.json"); !strings.Contains(body, `"count":9`) {
		t.Fatalf("owner fallback to ben's board: %s", body)
	}
	if err := e.UnpublishSite("ben", "board"); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := siteGet(s, "ada", "/sites/board"); code != 404 {
		t.Fatalf("unpublished site still answers: %d", code)
	}
	if _, err := e.siteTool(ada, "site_unpublish", "board", "", "", ""); err == nil {
		t.Fatal("unpublishing nothing succeeded")
	}
}

// The Sites page itself: publish and unpublish by form.
func TestSitesPageForms(t *testing.T) {
	e, _ := platformEngine(t)
	s := platformWeb(e)
	body, ct := formBody(url.Values{"name": {"mine"}, "title": {"Mine"}, "html": {sitePage}, "data": {`{"a":1}`}})
	code, page := asPerson(s, "ben", "POST", "/sites", body, ct)
	if code != 303 {
		t.Fatalf("publish form: %d %s", code, page)
	}
	if code, _, _ := siteGet(s, "ben", "/sites/mine"); code != 200 {
		t.Fatalf("form-published site: %d", code)
	}
	// A refused publish comes back with the problem and the form filled.
	body, ct = formBody(url.Values{"name": {"Bad Name"}, "html": {sitePage}})
	code, page = asPerson(s, "ben", "POST", "/sites", body, ct)
	if code != 409 || !strings.Contains(page, "lower-case") {
		t.Fatalf("bad name form: %d %s", code, page)
	}
	body, ct = formBody(url.Values{})
	code, _ = asPerson(s, "ben", "POST", "/sites/mine/unpublish", body, ct)
	if code != 303 {
		t.Fatalf("unpublish form: %d", code)
	}
	if code, _, _ := siteGet(s, "ben", "/sites/mine"); code != 404 {
		t.Fatalf("still up after unpublish form: %d", code)
	}
	// Ben cannot unpublish ada's site by form either.
	if _, _, err := e.PublishSite("ada", "hers", "Hers", sitePage, ""); err != nil {
		t.Fatal(err)
	}
	body, ct = formBody(url.Values{})
	asPerson(s, "ben", "POST", "/sites/hers/unpublish", body, ct)
	if code, _, _ := siteGet(s, "ada", "/sites/hers"); code != 200 {
		t.Fatal("ben unpublished ada's site")
	}
}

func TestSiteValidation(t *testing.T) {
	e, _ := platformEngine(t)
	for _, tc := range []struct{ name, page, data string }{
		{"", sitePage, ""}, {"UPPER", sitePage, ""}, {"-lead", sitePage, ""},
		{"has space", sitePage, ""}, {"a/b", sitePage, ""}, {"..", sitePage, ""},
		{strings.Repeat("a", 64), sitePage, ""},
		{"ok", "", ""}, {"ok", "  ", ""}, {"ok", sitePage, "not json"},
		{"ok", strings.Repeat("x", roomSite+1), ""},
		{"ok", sitePage, strings.Repeat("1", roomSiteDat+1)},
	} {
		if _, _, err := e.PublishSite("ada", tc.name, "", tc.page, tc.data); err == nil {
			t.Errorf("PublishSite(%q, %d bytes, %d data) succeeded", tc.name, len(tc.page), len(tc.data))
		}
	}
	if _, err := e.SiteData("ada", "never", `{}`); err == nil {
		t.Fatal("data for a site that does not exist succeeded")
	}
	if _, err := e.SiteData("ada", "never", ``); err == nil {
		t.Fatal("empty data succeeded")
	}
	// A site with no data answers an empty object, not an error.
	if _, _, err := e.PublishSite("ada", "bare", "", "<p>hi</p>", ""); err != nil {
		t.Fatal(err)
	}
	s := platformWeb(e)
	if code, _, body := siteGet(s, "ada", "/sites/bare/data.json"); code != 200 || body != "{}" {
		t.Fatalf("bare data: %d %s", code, body)
	}
	// A fragment with no head still gets its boot script.
	if _, _, body := siteGet(s, "ada", "/sites/bare"); !strings.Contains(body, "__ZMORA_SITE__") {
		t.Fatalf("fragment boot: %s", body)
	}
}

// Who may use the tools: a helper may publish and refresh (delegated
// dashboard work) but never take a site down; a private external seat
// gets none of them.
func TestSiteToolGates(t *testing.T) {
	helper := core.Task{Profile: "ada", Spec: core.Spec{ParentID: "t1"}}
	for _, tool := range []string{"site_publish", "site_data", "site_list"} {
		if p := core.ToolProblem(helper, tool); p != "" {
			t.Errorf("helper %s: %s", tool, p)
		}
	}
	if p := core.ToolProblem(helper, "site_unpublish"); p == "" {
		t.Fatal("helper may unpublish")
	}
	private := core.Task{Profile: "ada", Spec: core.Spec{Agent: &core.ByAgent{}}}
	for _, tool := range []string{"site_publish", "site_data", "site_list", "site_unpublish"} {
		if p := core.ToolProblem(private, tool); p == "" {
			t.Errorf("private seat may %s", tool)
		}
	}
	own := core.Task{Profile: "ada", Spec: core.Spec{Chat: true}}
	for _, tool := range []string{"site_publish", "site_data", "site_list", "site_unpublish"} {
		if p := core.ToolProblem(own, tool); p != "" {
			t.Errorf("own chat %s: %s", tool, p)
		}
	}
}

// Through the real front door: the page and its data need the sign-in,
// the polling token opens the data alone, and a wrong token is sent to
// sign in like any stranger.
func TestSitesThroughTheDoor(t *testing.T) {
	e, _ := platformEngine(t)
	if _, _, err := e.PublishSite("ada", "board", "Board", sitePage, `{"count":3}`); err != nil {
		t.Fatal(err)
	}
	ended, err := loadEnded(e.cfg.DataDir + "/sessions.json")
	if err != nil {
		t.Fatal(err)
	}
	s := &web{e: e, app: "Zmora", mux: http.NewServeMux(), keys: openKeys(e.cfg.DataDir),
		key: strings.Repeat("k", 32), listen: "127.0.0.1:7780", ended: ended}
	s.routes()
	get := func(path string, cookie *http.Cookie) (int, http.Header, string) {
		r := httptest.NewRequest("GET", "http://127.0.0.1:7780"+path, nil)
		r.RemoteAddr = "127.0.0.1:1234"
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code, w.Header(), w.Body.String()
	}
	if code, hdr, _ := get("/sites/board", nil); code != 303 || hdr.Get("Location") != "/login" {
		t.Fatalf("stranger at the site: %d %q", code, hdr.Get("Location"))
	}
	if code, hdr, _ := get("/sites/board/data.json", nil); code != 303 || hdr.Get("Location") != "/login" {
		t.Fatalf("stranger at the data: %d %q", code, hdr.Get("Location"))
	}
	meta, _, ok := e.findSite("ada", "board", false)
	if !ok {
		t.Fatal("site vanished")
	}
	if code, _, body := get("/sites/board/data.json?t="+meta.Token, nil); code != 200 || !strings.Contains(body, `"count":3`) {
		t.Fatalf("polling data: %d %s", code, body)
	}
	if code, hdr, _ := get("/sites/board/data.json?t=wrong", nil); code != 303 || hdr.Get("Location") != "/login" {
		t.Fatalf("wrong token: %d %q", code, hdr.Get("Location"))
	}
	// The token opens the data and nothing else.
	if code, hdr, _ := get("/sites/board?t="+meta.Token, nil); code != 303 || hdr.Get("Location") != "/login" {
		t.Fatalf("token at the page: %d %q", code, hdr.Get("Location"))
	}
	// Signed in as ada, the page itself answers.
	p, _ := e.cfg.Settings.Config().Person("ada")
	r := httptest.NewRequest("GET", "http://127.0.0.1:7780/", nil)
	w := httptest.NewRecorder()
	s.signIn(w, r, p)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("sign-in cookies: %v", cookies)
	}
	if code, _, body := get("/sites/board", cookies[0]); code != 200 || !strings.Contains(body, "__ZMORA_SITE__") {
		t.Fatalf("signed-in site: %d %s", code, body)
	}
	if code, _, body := get("/sites", cookies[0]); code != 200 || !strings.Contains(body, "Board") {
		t.Fatalf("signed-in list: %d", code)
	}
}
