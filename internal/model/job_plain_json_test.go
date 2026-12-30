package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// Dec 30, live: a title aside on the side model was held to its answer shape,
// so it replied with plain JSON and no tool call. The reader named that JSON
// as the complete call in a field nothing read any more, combined the empty
// list of calls, and panicked the daemon — on every restart, while the job
// stayed open, so the whole site answered bad gateway.
func TestAJobAnsweringInPlainJSONIsAComplete(t *testing.T) {
	for name, c := range map[string]struct {
		text  string
		title string
		kind  string
	}{
		"wrapped":  {`{"evidence":{"title":"Fix the gate"},"summary":"done"}`, "Fix the gate", core.ActComplete},
		"bare":     {`{"title":"Fix the gate"}`, "Fix the gate", core.ActComplete},
		"in prose": {"Here it is: {\"title\":\"Fix the gate\"}", "Fix the gate", core.ActComplete},
		"no json":  {"Fix the gate", "", core.ActInvalid},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, "data: {\"model\":\"side\",\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", c.text)
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		}))
		k, _ := KindOf("compatible")
		r := &Router{now: time.Now, http: http.DefaultClient, state: map[string]*state{}}
		job := core.Job{Kind: core.JobTitle}
		task := core.Task{Spec: core.Spec{Goal: "title it", Job: &job}}
		rep, err := r.callOpenAI(context.Background(), Provider{ID: "side", Kind: "compatible", URL: srv.URL}, k, "", task, core.ModelRequested{Plan: core.Plan{MaxTokens: 99}})
		srv.Close()
		if err != nil || rep.Action.Kind != c.kind {
			t.Errorf("%s: %+v %v", name, rep.Action, err)
			continue
		}
		if c.title != "" && !strings.Contains(string(rep.Action.Evidence), c.title) {
			t.Errorf("%s: evidence %s does not hold the title", name, rep.Action.Evidence)
		}
	}
}
