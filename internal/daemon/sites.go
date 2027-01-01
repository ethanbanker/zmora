package daemon

// Published sites: a page an agent built, kept at its own address
// (/sites/<name>) behind the sign-in, instead of dying as a file in one
// chat. Republishing the same name replaces the page in place, so the
// address a person bookmarked keeps working. A site may carry a data.json
// beside the page; the page polls it and redraws, and whoever keeps the
// numbers fresh (a schedule, a later task) replaces only the data with
// site_data, never the page.
//
// The page itself is agent-written HTML, so it runs as a stranger: the
// same opaque-origin sandbox as a file preview (lookPolicy), plus
// connect-src 'self' so it can poll its own data. An opaque origin holds
// no cookie, so the data address the page is handed carries a per-site
// token (rotated on every publish). The token opens that one data file
// and nothing else, and the sandbox gives the page no way to send it
// anywhere: no other connect, image, form or navigation target exists.
// Without the token, data.json needs the sign-in like everything else,
// and only its person (or an owner) may read it.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
)

const (
	sitesDir    = "sites"
	mostSites   = 50      // per person
	roomSite    = 2 << 20 // bytes of one page
	roomSiteDat = 1 << 20 // bytes of one data.json
	sitePolicy  = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; connect-src 'self'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'; webrtc 'block'"
)

var siteNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// Site is one published page, as its person sees it. Token is never shown:
// it rides only in the page handed to the signed-in reader.
type Site struct {
	Name        string
	Title       string
	Person      string
	Version     int
	Created     time.Time
	Updated     time.Time
	DataUpdated time.Time // zero: no data.json yet
	Size        int64
}

type siteMeta struct {
	Name        string    `json:"name"`
	Title       string    `json:"title,omitempty"`
	Person      string    `json:"person"`
	Version     int       `json:"version"`
	Token       string    `json:"token"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
	DataUpdated time.Time `json:"data_updated,omitzero"`
}

func (m siteMeta) site(size int64) Site {
	return Site{Name: m.Name, Title: m.Title, Person: m.Person, Version: m.Version,
		Created: m.Created, Updated: m.Updated, DataUpdated: m.DataUpdated, Size: size}
}

var sitesMu sync.Mutex // one publish at a time; sites are small and rare

// siteOf is whose folder a site lives in, hashed like attached files so a
// name in a path is never a person's name.
func siteOf(person string) string {
	h := sha256.Sum256([]byte("site\x00" + person))
	return hex.EncodeToString(h[:8])
}

func (e *Engine) siteDir(person, name string) string {
	return filepath.Join(e.cfg.DataDir, sitesDir, siteOf(person), name)
}

func checkSiteName(name string) error {
	if !siteNameRE.MatchString(name) {
		return fmt.Errorf("a site name is lower-case letters, digits and -, up to 63, starting with a letter or digit, such as morning-board; %q is not", name)
	}
	return nil
}

func checkSiteData(data string) error {
	if len(data) > roomSiteDat {
		return fmt.Errorf("data can be at most %d MB", roomSiteDat>>20)
	}
	if strings.TrimSpace(data) != "" && !json.Valid([]byte(data)) {
		return errors.New("data is not JSON; send the whole data.json as one JSON value, such as {\"rows\":[...]}")
	}
	return nil
}

func readSiteMeta(dir string) (siteMeta, error) {
	b, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return siteMeta{}, err
	}
	var m siteMeta
	if err := json.Unmarshal(b, &m); err != nil || checkSiteName(m.Name) != nil {
		return siteMeta{}, errors.New("the site record could not be read")
	}
	return m, nil
}

// PublishSite puts a page at /sites/<name> for this person, replacing the
// page of that name if there is one. Empty data leaves any data.json as it
// is; given data replaces it too.
func (e *Engine) PublishSite(person, name, title, page, data string) (Site, bool, error) {
	if err := checkSiteName(name); err != nil {
		return Site{}, false, err
	}
	if strings.TrimSpace(page) == "" {
		return Site{}, false, errors.New("the page is empty; send the whole HTML page")
	}
	if len(page) > roomSite {
		return Site{}, false, fmt.Errorf("a page can be at most %d MB; keep pictures and libraries out of it, or smaller", roomSite>>20)
	}
	if !utf8.ValidString(page) || strings.Contains(page, "\x00") {
		return Site{}, false, errors.New("the page is not HTML text")
	}
	if err := checkSiteData(data); err != nil {
		return Site{}, false, err
	}
	title = clip(title, 120)
	sitesMu.Lock()
	defer sitesMu.Unlock()
	dir := e.siteDir(person, name)
	meta, err := readSiteMeta(dir)
	created := err != nil
	if created {
		if mine, _ := e.listSites(person); len(mine) >= mostSites {
			return Site{}, false, fmt.Errorf("you already have %d sites; unpublish one first (site_list shows them)", mostSites)
		}
		meta = siteMeta{Name: name, Person: person, Created: time.Now()}
	}
	// A fresh token every publish: an address copied out of an old page
	// stops opening the data when the page is replaced.
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		return Site{}, false, err
	}
	meta.Title, meta.Token = title, hex.EncodeToString(tok)
	meta.Version++
	meta.Updated = time.Now()
	if strings.TrimSpace(data) != "" {
		meta.DataUpdated = meta.Updated
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Site{}, false, err
	}
	// Page and data first, the record last: a reader who sees the new
	// version sees the new page with it.
	if err := writeWhole(filepath.Join(dir, "index.html"), []byte(page)); err != nil {
		return Site{}, false, err
	}
	if strings.TrimSpace(data) != "" {
		if err := writeWhole(filepath.Join(dir, "data.json"), []byte(data)); err != nil {
			return Site{}, false, err
		}
	}
	about, err := json.Marshal(meta)
	if err != nil {
		return Site{}, false, err
	}
	if err := writeWhole(filepath.Join(dir, "meta.json"), about); err != nil {
		return Site{}, false, err
	}
	return meta.site(int64(len(page))), created, nil
}

// SiteData replaces only the data.json of a published site: how a schedule
// keeps a dashboard fresh without rebuilding its page.
func (e *Engine) SiteData(person, name, data string) (Site, error) {
	if err := checkSiteName(name); err != nil {
		return Site{}, err
	}
	if strings.TrimSpace(data) == "" {
		return Site{}, errors.New("data is empty; send the whole data.json as one JSON value")
	}
	if err := checkSiteData(data); err != nil {
		return Site{}, err
	}
	sitesMu.Lock()
	defer sitesMu.Unlock()
	dir := e.siteDir(person, name)
	meta, err := readSiteMeta(dir)
	if err != nil {
		return Site{}, fmt.Errorf("there is no site %q of yours to give data to; site_publish makes one, site_list shows yours", name)
	}
	if err := writeWhole(filepath.Join(dir, "data.json"), []byte(data)); err != nil {
		return Site{}, err
	}
	meta.DataUpdated = time.Now()
	about, _ := json.Marshal(meta)
	if err := writeWhole(filepath.Join(dir, "meta.json"), about); err != nil {
		return Site{}, err
	}
	return meta.site(0), nil
}

// UnpublishSite takes a site down. The address stops answering at once.
func (e *Engine) UnpublishSite(person, name string) error {
	if err := checkSiteName(name); err != nil {
		return err
	}
	sitesMu.Lock()
	defer sitesMu.Unlock()
	dir := e.siteDir(person, name)
	if _, err := readSiteMeta(dir); err != nil {
		return fmt.Errorf("there is no site %q of yours", name)
	}
	return os.RemoveAll(dir)
}

func (e *Engine) listSites(person string) ([]Site, error) {
	base := filepath.Join(e.cfg.DataDir, sitesDir, siteOf(person))
	es, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Site
	for _, x := range es {
		if !x.IsDir() || checkSiteName(x.Name()) != nil {
			continue
		}
		dir := filepath.Join(base, x.Name())
		meta, err := readSiteMeta(dir)
		if err != nil || meta.Person != person {
			continue
		}
		var size int64
		if fi, err := os.Stat(filepath.Join(dir, "index.html")); err == nil {
			size = fi.Size()
		}
		out = append(out, meta.site(size))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SitesOf lists one person's sites.
func (e *Engine) SitesOf(person string) []Site {
	out, _ := e.listSites(person)
	return out
}

// findSite resolves a name for a reader: their own site first, and for an
// owner anybody's. Anybody else learns nothing: no such site.
func (e *Engine) findSite(reader, name string, owner bool) (siteMeta, string, bool) {
	if checkSiteName(name) != nil {
		return siteMeta{}, "", false
	}
	dir := e.siteDir(reader, name)
	if meta, err := readSiteMeta(dir); err == nil && meta.Person == reader {
		return meta, dir, true
	}
	if !owner {
		return siteMeta{}, "", false
	}
	for _, p := range e.cfg.Settings.Config().People {
		if p.Name == reader {
			continue
		}
		dir := e.siteDir(p.Name, name)
		if meta, err := readSiteMeta(dir); err == nil && meta.Person == p.Name {
			return meta, dir, true
		}
	}
	return siteMeta{}, "", false
}

// siteByToken finds the one site whose data token this is. The token is
// the whole credential, so the comparison is constant-time and a wrong
// one says nothing about which sites exist.
func (e *Engine) siteByToken(name, token string) (siteMeta, string, bool) {
	if checkSiteName(name) != nil || token == "" {
		return siteMeta{}, "", false
	}
	for _, p := range e.cfg.Settings.Config().People {
		dir := e.siteDir(p.Name, name)
		meta, err := readSiteMeta(dir)
		if err == nil && meta.Person == p.Name &&
			subtle.ConstantTimeCompare([]byte(meta.Token), []byte(token)) == 1 {
			return meta, dir, true
		}
	}
	return siteMeta{}, "", false
}

// --- the agent's tools ---

func (e *Engine) siteTool(t core.Task, tool, name, title, page, data string) (string, error) {
	person := t.Profile
	switch tool {
	case "site_list":
		mine := e.SitesOf(person)
		if len(mine) == 0 {
			return "no sites published yet; site_publish puts a page at /sites/<name> behind the sign-in", nil
		}
		var b strings.Builder
		for _, s := range mine {
			fmt.Fprintf(&b, "/sites/%s — %s (version %d, published %s", s.Name,
				orWord(s.Title, "untitled"), s.Version, s.Updated.Format("2006-01-02 15:04"))
			if !s.DataUpdated.IsZero() {
				fmt.Fprintf(&b, ", data %s", s.DataUpdated.Format("2006-01-02 15:04"))
			}
			b.WriteString(")\n")
		}
		return strings.TrimRight(b.String(), "\n"), nil
	case "site_publish":
		s, created, err := e.PublishSite(person, name, title, page, data)
		if err != nil {
			return "", err
		}
		verb := "republished"
		if created {
			verb = "published"
		}
		e.noteChange(person, "%s the site /sites/%s (version %d)", verb, s.Name, s.Version)
		return fmt.Sprintf("%s /sites/%s (version %d). It is behind the sign-in; only %s%s can open it. Link it in your reply as [%s](/sites/%s). "+
			"To keep it fresh, replace only its data with site_data (the page polls data.json by itself if it was written to); republish the same name to change the page.",
			verb, s.Name, s.Version, person, ownerNote(e, person), orWord(s.Title, s.Name), s.Name), nil
	case "site_data":
		s, err := e.SiteData(person, name, data)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("data of /sites/%s replaced; an open page polling data.json shows it within its poll interval", s.Name), nil
	case "site_unpublish":
		if err := e.UnpublishSite(person, name); err != nil {
			return "", err
		}
		e.noteChange(person, "unpublished the site /sites/%s", name)
		return fmt.Sprintf("/sites/%s is down; the address no longer answers", name), nil
	}
	return "", fmt.Errorf("unknown site tool %q", tool)
}

func orWord(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func ownerNote(e *Engine, person string) string {
	if p, ok := e.cfg.Settings.Config().Person(person); ok && !p.Owner {
		return " and an owner"
	}
	return ""
}

// --- the pages ---

type SitesPage struct {
	Shell
	Items   []SiteItem
	Problem string
	Form    SiteForm // as typed, when it was refused
}

type SiteItem struct {
	Site
	Mine        bool // the viewer's own; an owner also sees everybody's
	UpdatedWord string
	DataWord    string
}

type SiteForm struct{ Name, Title, HTML, Data string }

func (s *web) sitesPage(sc scope) SitesPage {
	p := SitesPage{Shell: s.shell(sc, "Sites")}
	for _, person := range s.e.cfg.Settings.Config().People {
		if !sc.sees(person.Name) {
			continue
		}
		for _, site := range s.e.SitesOf(person.Name) {
			p.Items = append(p.Items, SiteItem{Site: site, Mine: person.Name == sc.me.Name,
				UpdatedWord: stamp(site.Updated), DataWord: stamp(site.DataUpdated)})
		}
	}
	sort.Slice(p.Items, func(i, j int) bool {
		if p.Items[i].Person != p.Items[j].Person {
			return p.Items[i].Person < p.Items[j].Person
		}
		return p.Items[i].Name < p.Items[j].Name
	})
	return p
}

func (s *web) siteRoutes() {
	s.mux.HandleFunc("GET /sites", func(w http.ResponseWriter, r *http.Request) {
		put(w, 200, s.sitesPage(s.scope(r)))
	})
	s.mux.HandleFunc("POST /sites", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		f := SiteForm{Name: strings.TrimSpace(r.PostForm.Get("name")),
			Title: strings.TrimSpace(r.PostForm.Get("title")),
			HTML:  r.PostForm.Get("html"), Data: r.PostForm.Get("data")}
		site, created, err := s.e.PublishSite(viewer(r).Name, f.Name, f.Title, f.HTML, f.Data)
		if err != nil {
			p := s.sitesPage(s.scope(r))
			p.Form, p.Problem = f, err.Error()
			put(w, 409, p)
			return
		}
		verb := "republished"
		if created {
			verb = "published"
		}
		s.e.noteChange(viewer(r).Name, "%s the site /sites/%s (version %d) from the Sites page", verb, site.Name, site.Version)
		http.Redirect(w, r, "/sites/"+site.Name, http.StatusSeeOther)
	})
	s.post("/sites/{name}/unpublish", func(r *http.Request) (string, error) {
		name := r.PathValue("name")
		if err := s.e.UnpublishSite(viewer(r).Name, name); err != nil {
			return "", err
		}
		s.e.noteChange(viewer(r).Name, "unpublished the site /sites/%s from the Sites page", name)
		return "/sites", nil
	})
	s.mux.HandleFunc("GET /sites/{name}", func(w http.ResponseWriter, r *http.Request) {
		meta, dir, ok := s.e.findSite(viewer(r).Name, r.PathValue("name"), viewer(r).Owner)
		if !ok {
			s.message(w, r, 404, "Not found", "There is no such site.")
			return
		}
		page, err := os.ReadFile(filepath.Join(dir, "index.html"))
		if err != nil {
			s.message(w, r, 404, "Not found", "There is no such site.")
			return
		}
		w.Header().Set("Content-Security-Policy", sitePolicy)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(withSiteBoot(string(page), meta)))
	})
	s.mux.HandleFunc("GET /sites/{name}/data.json", func(w http.ResponseWriter, r *http.Request) {
		meta, dir, ok := s.e.findSite(viewer(r).Name, r.PathValue("name"), viewer(r).Owner)
		if !ok {
			http.NotFound(w, r)
			return
		}
		serveSiteData(w, meta, dir)
	})
}

// withSiteBoot hands the page its data address. The script goes in the
// head when there is one, so the page's own scripts can read it; the name
// is charset-checked and the token is hex, so neither can break out.
func withSiteBoot(page string, meta siteMeta) string {
	boot := fmt.Sprintf(`<script>window.__ZMORA_SITE__={"name":%q,"dataUrl":"data.json?t=%s"};</script>`, meta.Name, meta.Token)
	lower := strings.ToLower(page)
	for _, at := range []string{"<head>", "<head ", "<html>", "<html "} {
		if i := strings.Index(lower, at); i >= 0 {
			end := strings.IndexByte(page[i:], '>')
			if end >= 0 {
				return page[:i+end+1] + boot + page[i+end+1:]
			}
		}
	}
	return boot + page
}

func serveSiteData(w http.ResponseWriter, meta siteMeta, dir string) {
	b, err := os.ReadFile(filepath.Join(dir, "data.json"))
	if err != nil {
		// A site with no data yet answers an empty object, so a polling
		// page has something well-formed to draw from.
		b = []byte("{}")
	}
	sum := sha256.Sum256(b)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("ETag", etag)
	w.Write(b)
}

// serveSiteDataByToken answers the polling page, which runs in an opaque
// origin and so carries no cookie. It is called from ServeHTTP before the
// sign-in gate; it acts only on a data.json address carrying a token, and
// a token that matches nothing falls through to the ordinary gate, which
// sends a browser to sign in and tells a stranger nothing.
func (s *web) serveSiteDataByToken(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "GET" {
		return false
	}
	name, ok := strings.CutPrefix(r.URL.Path, "/sites/")
	if !ok {
		return false
	}
	name, ok = strings.CutSuffix(name, "/data.json")
	token := r.URL.Query().Get("t")
	if !ok || strings.Contains(name, "/") || token == "" {
		return false
	}
	meta, dir, found := s.e.siteByToken(name, token)
	if !found {
		return false
	}
	// The opaque origin may read this one answer; without a token there
	// is no answer to read, so this opens nothing to other sites.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	serveSiteData(w, meta, dir)
	return true
}
