package main

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// series is one sample line of /metrics.
type series struct {
	name   string
	labels map[string]string
	value  float64
}

var (
	metricName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelName  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// parseMetrics reads the Prometheus text format strictly: every sample belongs to
// a family declared just before with HELP and TYPE, labels are quoted and escaped
// as the format says, and no series appears twice.
func parseMetrics(text string) ([]series, error) {
	if !strings.HasSuffix(text, "\n") {
		return nil, fmt.Errorf("does not end with a newline")
	}
	var out []series
	types, helped, seen := map[string]string{}, map[string]bool{}, map[string]bool{}
	family := ""
	for i, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		bad := func(f string, a ...any) error { return fmt.Errorf("line %d %q: %s", i+1, l, fmt.Sprintf(f, a...)) }
		if rest, ok := strings.CutPrefix(l, "# HELP "); ok {
			n, _, _ := strings.Cut(rest, " ")
			if !metricName.MatchString(n) || helped[n] {
				return nil, bad("help")
			}
			helped[n], family = true, n
			continue
		}
		if rest, ok := strings.CutPrefix(l, "# TYPE "); ok {
			n, kind, _ := strings.Cut(rest, " ")
			if n != family || types[n] != "" || (kind != "counter" && kind != "gauge") {
				return nil, bad("type")
			}
			types[n] = kind
			continue
		}
		if l == "" || strings.HasPrefix(l, "#") {
			return nil, bad("empty or comment")
		}
		s := series{labels: map[string]string{}}
		j := strings.IndexAny(l, "{ ")
		if j < 0 {
			return nil, bad("no value")
		}
		s.name, l = l[:j], l[j:]
		if s.name != family || types[family] == "" {
			return nil, bad("not of the family declared before it")
		}
		if types[family] == "counter" && !strings.HasSuffix(s.name, "_total") {
			return nil, bad("a counter without _total")
		}
		if strings.HasPrefix(l, "{") {
			l = l[1:]
			for !strings.HasPrefix(l, "}") {
				k, rest, ok := strings.Cut(l, `="`)
				if !ok || !labelName.MatchString(k) {
					return nil, bad("label name")
				}
				var v strings.Builder
				for l = rest; ; {
					if l == "" {
						return nil, bad("label not closed")
					}
					c := l[0]
					l = l[1:]
					if c == '"' {
						break
					}
					if c == '\n' {
						return nil, bad("raw newline")
					}
					if c == '\\' {
						if l == "" {
							return nil, bad("escape at the end")
						}
						switch l[0] {
						case '\\':
							v.WriteByte('\\')
						case '"':
							v.WriteByte('"')
						case 'n':
							v.WriteByte('\n')
						default:
							return nil, bad("unknown escape")
						}
						l = l[1:]
						continue
					}
					v.WriteByte(c)
				}
				if _, twice := s.labels[k]; twice {
					return nil, bad("label twice")
				}
				s.labels[k] = v.String()
				if strings.HasPrefix(l, ",") {
					l = l[1:]
				} else if !strings.HasPrefix(l, "}") {
					return nil, bad("after a label")
				}
			}
			l = l[1:]
		}
		v, ok := strings.CutPrefix(l, " ")
		if !ok || strings.Contains(v, " ") {
			return nil, bad("value")
		}
		var err error
		if s.value, err = strconv.ParseFloat(v, 64); err != nil {
			return nil, bad("value: %v", err)
		}
		id := fmt.Sprint(s.name, s.labels)
		if seen[id] {
			return nil, bad("series twice")
		}
		seen[id] = true
		out = append(out, s)
	}
	return out, nil
}

func sum(ss []series, name string, match ...string) (n float64) {
	for _, s := range ss {
		ok := s.name == name
		for i := 0; ok && i+1 < len(match); i += 2 {
			ok = s.labels[match[i]] == match[i+1]
		}
		if ok {
			n += s.value
		}
	}
	return n
}

func TestTheParserIsStrict(t *testing.T) {
	good := "# HELP x_total a\n# TYPE x_total counter\nx_total{a=\"q\\\"\\\\\\n\",b=\"\"} 1\nx_total 2.5\n"
	if ss, err := parseMetrics(good); err != nil || len(ss) != 2 || ss[0].labels["a"] != "q\"\\\n" {
		t.Fatal(ss, err)
	}
	for _, bad := range []string{
		"x 1\n", "# HELP x a\n# TYPE x gauge\nx 1", "# HELP x a\n# TYPE x gauge\nx{a=\"b} 1\n", "# HELP x a\n# TYPE x gauge\nx{a=\"\\t\"} 1\n",
		"# HELP x a\n# TYPE x gauge\nx 1\nx 1\n", "# HELP x a\n# TYPE x counter\nx 1\n", "# HELP x a\n# TYPE x gauge\ny 1\n", "# HELP x a\n# TYPE x gauge\nx one\n",
	} {
		if _, err := parseMetrics(bad); err == nil {
			t.Errorf("took %q", bad)
		}
	}
}

// /metrics takes a key, counts what that key's person may see, and says nothing
// that names a task, a goal or a person.
func TestMetrics(t *testing.T) {
	r := newFresh(t)
	box := newServer(t)
	ada := r.signIn()
	ada.provider("Box", box.URL, false)
	ada.chain("worker", "tell", "box")
	sp := plain(core.TierOrchestrator, core.Board)
	sp.Goal = "GOAL-NOT-IN-METRICS"
	done := r.settled(r.as("ada", sp))
	if done.State != core.StateDone {
		t.Fatal(done.State, done.Detail)
	}
	token := tokenRE.FindString(words(ada.must("/people", "name", "Ben", "owner", "false")))
	jar, _ := cookiejar.New(nil)
	bens := &person{r, ada.base, &http.Client{Jar: jar, Timeout: 20 * time.Second}}
	bens.must("/login", "token", token)
	blocked := r.settled(r.as("ben", sp))

	none := &program{r: r, base: ada.base}
	for _, key := range []string{"", "zk_" + strings.Repeat("A", 43)} {
		none.key = key
		if code, b := none.send("GET", "/metrics", nil); code != 401 || strings.Contains(b, "tasks") {
			t.Fatalf("without a key: %d %s", code, b)
		}
	}

	read := func(g *program) []series {
		t.Helper()
		code, b := g.send("GET", "/metrics", nil)
		if code != 200 {
			t.Fatalf("%d %s", code, b)
		}
		for _, secret := range []string{done.ID, blocked.ID, sp.Goal, box.URL[len("http://"):]} {
			if strings.Contains(b, secret) {
				t.Errorf("%q is in the metrics", secret)
			}
		}
		ss, err := parseMetrics(b)
		if err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		for _, s := range ss {
			for k, v := range s.labels {
				if v == "ada" || v == "ben" || strings.Contains(v, "@") {
					t.Errorf("%s has %s=%q", s.name, k, v)
				}
			}
		}
		return ss
	}
	all := read(ada.newKey("prometheus"))
	if sum(all, "zmora_tasks", "state", "done") < 1 || sum(all, "zmora_tasks", "state", "blocked") < 1 {
		t.Fatalf("an owner does not see everyone's tasks: %+v", all)
	}
	if sum(all, "zmora_model_calls_total", "provider", "box", "tier", "worker") < 1 || sum(all, "zmora_model_tokens_total", "provider", "box", "direction", "out") < 100 {
		t.Fatalf("no calls: %+v", all)
	}
	if sum(all, "zmora_provider_up", "provider", "box") != 1 || sum(all, "zmora_hand_up") != 1 || sum(all, "zmora_record_bytes") <= 0 || sum(all, "zmora_build_info") != 1 {
		t.Fatalf("%+v", all)
	}
	his := read(bens.newKey("his"))
	if sum(his, "zmora_tasks", "state", "done") != 0 || sum(his, "zmora_tasks", "state", "blocked") != 1 || sum(his, "zmora_model_calls_total") != 0 {
		t.Fatalf("ben's key counts what is not his: %+v", his)
	}
	if sum(his, "zmora_provider_up") != 0 {
		t.Fatal("ben's key sees ada's provider")
	}
	// Past the most that are named, the rest share one line.
	for i := range 65 {
		r.cliOK("providers", "add", "local", "--name", fmt.Sprintf("More %d", i), "--url", box.URL+"/v1", "--as", "ada")
	}
	if many := read(ada.newKey("many")); sum(many, "zmora_provider_up", "provider", "other") != 1 || sum(many, "zmora_provider_up") != 65 {
		t.Fatalf("%v providers up, want 64 and the others as one", sum(many, "zmora_provider_up"))
	}
	kill9(r.hand)
	if sum(read(ada.newKey("again")), "zmora_hand_up") != 0 {
		t.Fatal("the hand is gone but up")
	}
}
