package daemon

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/store"
)

// Choosing a model: what a provider says it has, in words a person can choose by.

// ModelRow is one model to choose.
type ModelRow struct {
	ID    string `json:"id"`
	Also  string `json:"also,omitempty"` // the full name behind a short one
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
	Facts string `json:"facts"`
	Use   string `json:"use,omitempty"`   // embed or other: not for writing text
	Small int    `json:"small,omitempty"` // what it can take in, if long work needs more
	Price bool   `json:"price,omitempty"` // the provider says what it costs
}

// PickList is what the page's script chooses from. Asked is when the provider was.
type PickList struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Bill   string     `json:"bill"`
	Asked  string     `json:"asked,omitempty"`
	Models []ModelRow `json:"models"`
}

// uiBook is the lists for the script on the page. What a person cannot see in a name is
// written as an escape, which the script turns back: a name has to be posted unchanged.
func uiBook(items []ProviderItem) string {
	b, _ := json.Marshal(pickLists(items))
	var out strings.Builder
	for _, r := range string(b) {
		if r > 0xffff {
			out.WriteRune(r)
		} else if Visible(string(r)) != string(r) {
			fmt.Fprintf(&out, `\u%04x`, r)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func pickLists(items []ProviderItem) []PickList {
	out := []PickList{}
	for _, it := range items {
		l := PickList{ID: it.ID, Name: Visible(it.Name), Bill: uiBilling(it.Billing).Word, Asked: it.Asked, Models: it.Models}
		if l.Models == nil {
			l.Models = []ModelRow{}
		}
		out = append(out, l)
	}
	return out
}

// roomy is how much a model has to take in for the earlier steps of a long task to fit
// without being told; see model.Config.History.
const roomy = 80_000

func modelRow(m model.ModelInfo, billing string, speed float64) ModelRow {
	r := ModelRow{ID: m.ID, Also: m.Also, Name: Visible(m.Name), About: Visible(m.About), Use: m.Use, Price: m.PriceIn != nil && m.PriceOut != nil}
	if r.Name == "" {
		r.Name = strings.TrimSuffix(m.ID[strings.LastIndexByte(m.ID, '/')+1:], ".gguf")
	}
	if m.Context > 0 && m.Context < roomy {
		r.Small = m.Context
	}
	var f []string
	add := func(s string) { f = append(f, s) }
	if m.Params > 0 {
		add(tally(float64(m.Params)) + " parameters")
	}
	if m.Context > 0 {
		add("takes in " + tally(float64(m.Context)) + " tokens")
	}
	switch {
	case m.Use == model.UseEmbed:
		add("for memory search")
	case m.Use == model.UseOther:
		add("not for text")
	case len(m.Can) > 0:
		add(strings.Join(m.Can, ", "))
	}
	switch {
	case billing == model.Free:
		add("free")
	case billing == model.Subscription:
		add("in your plan")
	case r.Price && *m.PriceIn == 0 && *m.PriceOut == 0:
		add("no charge")
	case r.Price:
		add(fmt.Sprintf("$%s in, $%s out per million", cents(*m.PriceIn), cents(*m.PriceOut)))
	default:
		add("price not listed")
	}
	if speed > 0 {
		add(fmt.Sprintf("about %.0f tokens a second here", math.Max(1, speed)))
	}
	r.Facts = strings.Join(f, " · ")
	return r
}

// tally is 262144 as 262k and 31577940288 as 31.6B.
func tally(n float64) string {
	for _, u := range []struct {
		at   float64
		name string
	}{{1e12, "T"}, {1e9, "B"}, {1e6, "M"}, {1e3, "k"}} {
		if n >= u.at {
			x := n / u.at
			if x >= 100 {
				return strconv.FormatFloat(math.Floor(x), 'f', 0, 64) + u.name
			}
			return strconv.FormatFloat(math.Round(x*10)/10, 'f', -1, 64) + u.name
		}
	}
	return strconv.Itoa(int(n))
}

func cents(usd float64) string {
	return strconv.FormatFloat(math.Round(usd*1000)/1000, 'f', -1, 64)
}

// modelRows are the models of a provider: what it said, or the names its kind is known
// to take. asked is false for the second.
func modelRows(st model.Status, k model.Kind, speeds []store.Speed) (rows []ModelRow, asked bool) {
	list := st.Models
	if asked = len(list) > 0; !asked {
		for _, m := range k.Models {
			list = append(list, model.ModelInfo{ID: m, Name: uiUpper(m)})
		}
	}
	for _, m := range list {
		var speed float64
		for _, s := range speeds {
			if s.Provider == st.ID && m.Is(s.Model) {
				speed = s.PerSecond
			}
		}
		rows = append(rows, modelRow(m, st.Billing, speed))
	}
	return rows, asked
}

func findRow(rows []ModelRow, name string) (ModelRow, bool) {
	name, _, _ = strings.Cut(name, "[")
	i := slices.IndexFunc(rows, func(r ModelRow) bool { return r.ID == name })
	if i < 0 && name != "" {
		i = slices.IndexFunc(rows, func(r ModelRow) bool { return r.Also == name })
	}
	if i < 0 {
		return ModelRow{}, false
	}
	return rows[i], true
}

// unfit says why a chosen model may not do for this work, or "". It is a warning: some
// servers answer to names they do not list.
func unfit(it ProviderItem, name, tier string) string {
	row, ok := findRow(it.Models, name)
	switch {
	case name == "" || it.Asked == "":
		return ""
	case !ok:
		return fmt.Sprintf("%s does not list a model called %s. Unless you know that it takes this name, choose one from its list.", it.Name, name)
	case tier == core.RoleEmbed && row.Use != model.UseEmbed:
		return row.Name + " writes text. This work needs a model that turns text into numbers; those usually have “embed” in their name."
	case tier != core.RoleEmbed && row.Use == model.UseEmbed:
		return row.Name + " turns text into numbers for a search. It cannot do this work."
	case row.Use == model.UseOther:
		return row.Name + " is not made for text. It cannot do this work."
	}
	return ""
}

// Refreshed is the answer to asking a provider for its models again.
type Refreshed struct {
	OK     bool     `json:"ok"`
	Detail string   `json:"detail,omitempty"`
	TookMS int64    `json:"took_ms"`
	List   PickList `json:"list"`
}

// modelRoutes: whoever may use a provider may ask which models it has. That costs
// nothing, and it is the test of the connection too.
func (s *web) modelRoutes() {
	s.mux.HandleFunc("POST /providers/{id}/models", func(w http.ResponseWriter, r *http.Request) {
		me, cfg := viewer(r), s.e.cfg.Settings.Config()
		p, ok := cfg.Provider(r.PathValue("id"))
		if !ok || !p.MayUse(me.Name) {
			refuse(w, 404, "there is no such provider")
			return
		}
		t := s.check(r.Context(), p.ID)
		out := Refreshed{OK: t.OK, Detail: t.Detail, TookMS: t.TookMS, List: pickLists([]ProviderItem{s.item(cfg, p, me, s.speeds())})[0]}
		if out.OK && out.List.Asked == "" {
			out.Detail = "It answers, but it has no list of models. Type the name yourself."
		}
		reply(w, 200, out)
	})
}

func (s *web) speeds() []store.Speed {
	v, _ := s.e.store.Speeds() // only something to go by
	return v
}

// asked is when a provider last said which models it has, for a page.
func asked(st model.Status, ok bool) string {
	if !ok {
		return ""
	}
	if st.Listed.IsZero() {
		return stamp(time.Now())
	}
	return stamp(st.Listed)
}
