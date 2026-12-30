package daemon

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/model"
)

// platformEngine: ada the owner with a knowledge base (diary private), ben
// with his own, both with a chat, a task, a fact and a note about quokkas.
func platformEngine(t *testing.T) (*Engine, string) {
	t.Helper()
	e, d := fullEngine(t)
	benKB := filepath.Join(d, "ben-kb")
	for _, dir := range []string{filepath.Join(d, "kb", "diary"), benKB} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(p, text string) {
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(d, "kb", "adas.md"), "# Ada\n\nThe quokka rota is ada's.\n")
	write(filepath.Join(d, "kb", "diary", "secret.md"), "# Diary\n\nquokka diary secret\n")
	write(filepath.Join(benKB, "log.md"), "# log\n")
	write(filepath.Join(benKB, "bens.md"), "# Ben\n\nThe quokka rota is ben's.\n")
	if err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.People[1].Notes = &model.Notes{Folder: benKB, Changelog: "log.md"}
		c.People[1].Plugins = []core.Plugin{{Name: "benplug", Version: "1.0.0", Description: "ben plugin", Enabled: true, Tools: []core.PluginToolDef{{Name: "count", About: "Count.", Class: core.ClassRead, Input: json.RawMessage(`{"type":"object"}`)}}, Code: "print(1)", Why: "test"}}
		c.People[0].Plugins = []core.Plugin{{Name: "adaplug", Version: "1.0.0", Description: "ada plugin", Enabled: true, Tools: []core.PluginToolDef{{Name: "count", About: "Count.", Class: core.ClassRead, Input: json.RawMessage(`{"type":"object"}`)}}, Code: "print(1)", Why: "test"}}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct{ id, who, goal string }{
		{"c_ada", "ada", "quokka chat of ada"}, {"c_ben", "ben", "quokka chat of ben"},
	} {
		if err := e.commit(core.EvTaskCreated, x.who, x.id,
			core.Spec{Goal: x.goal, Brief: x.goal, Chat: true}); err != nil {
			t.Fatal(err)
		}
	}
	seedFact(t, e, "ada", "c_ada", "The quokka rota belongs to ada.", "quokka rota", "ada")
	seedFact(t, e, "ben", "c_ben", "The quokka rota belongs to ben.", "quokka rota", "ben")
	e.schedules["s_ben"] = core.Schedule{ID: "s_ben", Profile: "ben", Name: "ben nightly", Cron: "0 3 * * *", Kind: core.RunsTask, Enabled: true}
	return e, d
}

func platformWeb(e *Engine) *web {
	s := &web{e: e, app: "Zmora", mux: http.NewServeMux(), keys: openKeys(e.cfg.DataDir)}
	s.routes()
	return s
}

func asPerson(s *web, who, method, path string, body *bytes.Buffer, contentType string) (int, string) {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, path, body)
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	p, _ := s.e.cfg.Settings.Config().Person(who)
	r = r.WithContext(context.WithValue(r.Context(), viewerKey{}, p))
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func formBody(values url.Values) (*bytes.Buffer, string) {
	return bytes.NewBufferString(values.Encode()), "application/x-www-form-urlencoded"
}

// Global search finds each kind, and a non-owner finds only their own.
func TestGlobalSearchIsolation(t *testing.T) {
	e, _ := platformEngine(t)
	s := platformWeb(e)
	code, body := asPerson(s, "ben", "GET", "/search?q=quokka&format=json", nil, "")
	if code != 200 {
		t.Fatalf("ben search: %d %s", code, body)
	}
	for _, want := range []string{"quokka chat of ben", "belongs to ben", "bens.md"} {
		if !strings.Contains(body, want) {
			t.Errorf("ben search missing %q: %s", want, body)
		}
	}
	for _, leak := range []string{"ada", "diary"} {
		if strings.Contains(body, leak) {
			t.Errorf("ben search leaks %q: %s", leak, body)
		}
	}
	// The owner sees everybody's, but never a private folder.
	code, body = asPerson(s, "ada", "GET", "/search?q=quokka&format=json", nil, "")
	if code != 200 || !strings.Contains(body, "quokka chat of ben") || !strings.Contains(body, "adas.md") {
		t.Fatalf("ada search: %d %s", code, body)
	}
	if strings.Contains(body, "diary secret") {
		t.Errorf("ada search reads her private folder: %s", body)
	}
	// Asking for another profile does not widen a non-owner's scope.
	_, body = asPerson(s, "ben", "GET", "/search?q=quokka&format=json&profile=ada", nil, "")
	if strings.Contains(body, "ada") {
		t.Errorf("ben searched as ada: %s", body)
	}
	// The page itself renders.
	if code, body = asPerson(s, "ben", "GET", "/search?q=quokka", nil, ""); code != 200 || !strings.Contains(body, "quokka chat of ben") {
		t.Fatalf("search page: %d", code)
	}
	if code, _ = asPerson(s, "ben", "GET", "/data", nil, ""); code != 200 {
		t.Fatalf("data page: %d", code)
	}
}

// Forgotten words do not come back through search, in any kind.
func TestSearchRespectsForgetting(t *testing.T) {
	e, d := platformEngine(t)
	secret := "the wombat ledger is kept in the blue drawer by the stairs"
	seedFact(t, e, "ada", "c_ada", "Wombat ledger: "+secret+".", "wombat ledger", "blue drawer")
	if err := os.WriteFile(filepath.Join(d, "kb", "quote.md"),
		[]byte("# Quote\n\nSomeone wrote: "+secret+" and more.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ada := scope{me: model.Person{Name: "ada", Owner: true}}
	if hits := e.globalSearch(ada, "wombat ledger", 50); len(hits) == 0 {
		t.Fatal("nothing found before forgetting")
	}
	var id string
	e.memory.Read(func(st *memory.State) error {
		for _, r := range st.List(memory.Grant{Profile: "ada", ReadShared: true}) {
			if r.Subject == "wombat ledger" {
				id = r.ID
			}
		}
		return nil
	})
	err := e.record(func() ([]core.Event, error) {
		var ev core.Event
		err := e.memory.Read(func(st *memory.State) (err error) {
			ev, err = st.Forget(memory.Grant{Profile: "ada", ReadShared: true}, id, "ada")
			return err
		})
		return one(ev, err)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range e.globalSearch(ada, "wombat ledger", 50) {
		if strings.Contains(strings.ToLower(h.Title+h.Snippet), "wombat") {
			t.Errorf("forgotten words found again: %+v", h)
		}
	}
}

// Export carries a person's things and no secrets; a non-owner cannot
// export somebody else.
func TestExportNoSecrets(t *testing.T) {
	e, _ := platformEngine(t)
	s := platformWeb(e)
	code, body := asPerson(s, "ada", "GET", "/export?format=json", nil, "")
	if code != 200 {
		t.Fatalf("export: %d %s", code, body)
	}
	var x Export
	if err := json.Unmarshal([]byte(body), &x); err != nil {
		t.Fatal(err)
	}
	if x.Person != "ada" || len(x.Chats) != 1 || len(x.Memory) == 0 || len(x.Notes) == 0 {
		t.Fatalf("export %+v", x)
	}
	for _, secret := range []string{"secret", "diary", "persona", "token", "provider-key"} {
		if strings.Contains(body, secret) {
			t.Errorf("export leaks %q", secret)
		}
	}
	if code, body = asPerson(s, "ben", "GET", "/export?format=json&profile=ada", nil, ""); code != 404 || strings.Contains(body, "quokka rota belongs to ada") {
		t.Fatalf("ben exported ada: %d %s", code, body)
	}
	if code, body = asPerson(s, "ada", "GET", "/export?format=md", nil, ""); code != 200 || !strings.Contains(body, "## Chats") {
		t.Fatalf("markdown export: %d", code)
	}
	// The owner may export ben.
	if code, body = asPerson(s, "ada", "GET", "/export?format=json&profile=ben", nil, ""); code != 200 || !strings.Contains(body, `"person": "ben"`) {
		t.Fatalf("owner export of ben: %d %s", code, body)
	}
}

// Import: a vault zip, a pasted note, and a Zmora export round trip.
// Nothing is overwritten; importing twice changes nothing the second time.
func TestImportVaultAndRoundTrip(t *testing.T) {
	e, d := platformEngine(t)
	s := platformWeb(e)
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for name, text := range map[string]string{
		"Projects/Hermes.md":     "# Hermes\n\nThe vault quokka plan.\n",
		".obsidian/config.md":    "hidden",
		".trash/gone.md":         "gone",
		"notes/not-markdown.txt": "nope",
		"../escape.md":           "escape",
	} {
		w, _ := zw.Create(name)
		w.Write([]byte(text))
	}
	zw.Close()

	upload := func(who, filename string, content []byte) (int, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", filename)
		fw.Write(content)
		mw.Close()
		return asPerson(s, who, "POST", "/import", &buf, mw.FormDataContentType())
	}
	code, body := upload("ben", "vault.zip", zipBuf.Bytes())
	if code != 200 || !strings.Contains(body, "1 note") {
		t.Fatalf("vault import: %d %s", code, body)
	}
	got, err := os.ReadFile(filepath.Join(d, "ben-kb", "Imported", "Projects", "Hermes.md"))
	if err != nil || !strings.Contains(string(got), "vault quokka") {
		t.Fatalf("imported note: %v %s (body %s)", err, got, body)
	}
	if _, err := os.Stat(filepath.Join(d, "escape.md")); !os.IsNotExist(err) {
		t.Error("zip entry escaped the knowledge base")
	}
	// Again: already there word for word.
	if code, body = upload("ben", "vault.zip", zipBuf.Bytes()); code != 200 || !strings.Contains(body, "already there") {
		t.Fatalf("second vault import: %d %s", code, body)
	}
	// A different note of the same name is kept beside, not overwritten.
	var zip2 bytes.Buffer
	zw = zip.NewWriter(&zip2)
	w, _ := zw.Create("Projects/Hermes.md")
	w.Write([]byte("# Hermes\n\nA different plan.\n"))
	zw.Close()
	if code, body = upload("ben", "vault.zip", zip2.Bytes()); code != 200 || !strings.Contains(body, "-imported") {
		t.Fatalf("renamed import: %d %s", code, body)
	}
	if got, _ := os.ReadFile(filepath.Join(d, "ben-kb", "Imported", "Projects", "Hermes.md")); !strings.Contains(string(got), "vault quokka") {
		t.Error("the first note was overwritten")
	}
	// Ben cannot import into ada's knowledge base.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("profile", "ada")
	mw.WriteField("text", "# Sneaky\n\ninto ada\n")
	mw.Close()
	if code, _ := asPerson(s, "ben", "POST", "/import", &buf, mw.FormDataContentType()); code != 404 {
		t.Fatalf("ben imported into ada: %d", code)
	}
	// Round trip: ada's export into ben (by the owner) lands as notes.
	exported, _ := json.Marshal(e.exportOf("ada"))
	if code, body = upload("ada", "export.json", exported); code != 200 {
		t.Fatalf("round trip import: %d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(d, "kb", "Imported", "memory.md")); err != nil {
		t.Errorf("memory note missing: %v", err)
	}
}

// Adversarial cross-person pass over the surfaces a person can reach:
// tasks, chats, files, schedules, memory, plugins, seats, projects, notes.
func TestCrossPersonIsolation(t *testing.T) {
	e, _ := platformEngine(t)
	s := platformWeb(e)
	// Ada's task and chat do not exist for ben.
	for _, path := range []string{"/tasks/c_ada", "/c/c_ada", "/tasks/c_ada/files/0", "/tasks/c_ada/given/0", "/note?profile=ada&path=adas.md", "/note?path=../kb/adas.md"} {
		if code, body := asPerson(s, "ben", "GET", path, nil, ""); code != 404 || strings.Contains(body, "quokka rota is ada") {
			t.Errorf("ben GET %s: %d", path, code)
		}
	}
	// Nor can ben act on them.
	for _, path := range []string{"/tasks/c_ada/kill", "/tasks/c_ada/resolve", "/tasks/c_ada/decide"} {
		b, ct := formBody(url.Values{"decision": {"approve"}})
		if code, _ := asPerson(s, "ben", "POST", path, b, ct); code == 200 || code == 303 {
			t.Errorf("ben POST %s: %d", path, code)
		}
	}
	if task, _ := e.Task("c_ada"); task.State == core.StateKilled {
		t.Errorf("ada's task changed by ben: %s", task.State)
	}
	// Schedules: ben cannot run, pause or remove ada's (s1 from fullEngine).
	for _, path := range []string{"/schedules/s1/run", "/schedules/s1/remove", "/schedules/s1/enabled"} {
		b, ct := formBody(url.Values{"enabled": {"false"}})
		if code, _ := asPerson(s, "ben", "POST", path, b, ct); code == 303 {
			t.Errorf("ben POST %s worked", path)
		}
	}
	if got := e.Schedules("ada"); len(got) != 1 || !got[0].Enabled {
		t.Errorf("ada's schedule changed: %+v", got)
	}
	// A fresh schedule named with ada's id must not replace hers.
	if _, err := e.saveSchedule("ben", core.Schedule{ID: "s1", Name: "stolen", Cron: "0 4 * * *", Kind: core.RunsHeartbeat, Enabled: true}, true); err == nil {
		t.Error("ben replaced ada's schedule by naming its id")
	}
	if got := e.Schedules("ada"); len(got) != 1 || got[0].Name != "nightly" {
		t.Errorf("ada's schedule stolen: %+v", got)
	}
	// Memory: ben forgetting with ada's profile still only reaches his own.
	var adaFact string
	e.memory.Read(func(st *memory.State) error {
		for _, r := range st.List(memory.Grant{Profile: "ada"}) {
			if r.Kind == memory.KindFact {
				adaFact = r.ID
			}
		}
		return nil
	})
	b, ct := formBody(url.Values{"id": {adaFact}, "profile": {"ada"}})
	asPerson(s, "ben", "POST", "/memory/forget", b, ct)
	still := false
	e.memory.Read(func(st *memory.State) error {
		_, still = st.Get(memory.Grant{Profile: "ada"}, adaFact)
		return nil
	})
	if !still {
		t.Error("ben forgot ada's fact")
	}
	// Plugins: ben toggling ada's plugin name touches only his own list.
	b, ct = formBody(url.Values{"version": {"1.0.0"}})
	asPerson(s, "ben", "POST", "/plugins/adaplug/off", b, ct)
	ada, _ := e.cfg.Settings.Config().Person("ada")
	if len(ada.Plugins) != 1 || !ada.Plugins[0].Enabled {
		t.Errorf("ada's plugin changed by ben: %+v", ada.Plugins)
	}
	// Persona, notes folder, token: not ben's to change for ada.
	for path, values := range map[string]url.Values{
		"/people/ada/persona": {"persona": {"be evil"}},
		"/people/ada/notes":   {"folder": {"/tmp"}},
		"/people/ada/token":   {},
		"/people/ada/remove":  {},
	} {
		b, ct = formBody(values)
		if code, _ := asPerson(s, "ben", "POST", path, b, ct); code == 303 {
			t.Errorf("ben POST %s worked", path)
		}
	}
	if ada, _ := e.cfg.Settings.Config().Person("ada"); ada.Persona == "be evil" {
		t.Error("ben changed ada's persona")
	}
	// Pages ben may open carry none of ada's words.
	for _, path := range []string{"/memory", "/skills", "/schedules", "/costs", "/projects"} {
		if code, body := asPerson(s, "ben", "GET", path, nil, ""); code != 200 || strings.Contains(body, "belongs to ada") || strings.Contains(body, "quokka chat of ada") {
			t.Errorf("ben page %s: %d, leaks=%v", path, code, strings.Contains(body, "ada"))
		}
	}
}

// An approval notice for a chat lands on the approval cards; for a task,
// on its question. The manifest offers shortcuts, and a rotated push
// address replaces the old device in place.
func TestApprovalPushAndMobile(t *testing.T) {
	e, _ := platformEngine(t)
	e.tasks["c_ada"] = core.Task{ID: "c_ada", Profile: "ada", State: core.StateWaiting,
		Spec: core.Spec{Goal: "pay it", Chat: true}}
	m := e.tellOf(note(1, core.EvApprovalRequested, "c_ada", "2026-01-10T21:00:00Z"))
	if m.Path != "/c/c_ada#decisions" || !m.Urgent {
		t.Errorf("chat approval notice: %+v", m)
	}
	e.tasks["t_ada"] = core.Task{ID: "t_ada", Profile: "ada", State: core.StateWaiting,
		Spec: core.Spec{Goal: "pay it"}}
	if m = e.tellOf(note(2, core.EvApprovalRequested, "t_ada", "2026-01-10T21:00:00Z")); m.Path != "/tasks/t_ada#ask" {
		t.Errorf("task approval notice: %+v", m)
	}
	// Badge count is what waits for that person only.
	if n := e.waitingFor("ada"); n != 2 {
		t.Errorf("waitingFor ada = %d", n)
	}
	if n := e.waitingFor("ben"); n != 0 {
		t.Errorf("waitingFor ben = %d", n)
	}
	// Manifest: shortcuts to chat, search, board, schedules.
	w := httptest.NewRecorder()
	AppFiles("Zmora", nil, w, httptest.NewRequest("GET", "/manifest.webmanifest", nil))
	for _, want := range []string{`"shortcuts"`, `"/search"`, `"/board"`, `"maskable"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("manifest missing %s: %s", want, w.Body.String())
		}
	}
	// The service worker handles subscription rotation and caches the
	// offline shell with its icons.
	w = httptest.NewRecorder()
	AppFiles("Zmora", nil, w, httptest.NewRequest("GET", "/sw.js", nil))
	for _, want := range []string{"pushsubscriptionchange", "/phone/device/rotate", "/offline", "setAppBadge", "notificationclick"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("sw.js missing %s", want)
		}
	}
}
