package daemon

import (
	"testing"
	"time"
)

func TestAnAgentLineSaysItsState(t *testing.T) {
	now := time.Now()
	ago, soon := stamp(now.Add(-time.Hour)), stamp(now.Add(time.Hour))
	for _, c := range []struct {
		name, want string
		k          APIKey
	}{
		{"waiting", "waiting", APIKey{LinkEnds: soon, Agent: &Rights{}}},
		{"late", "link ran out", APIKey{LinkEnds: ago, Agent: &Rights{}}},
		{"on", "connected", APIKey{Hash: "x", Agent: &Rights{}}},
		{"over", "over", APIKey{Hash: "x", Agent: &Rights{Ends: ago}}},
		{"over unused", "over", APIKey{LinkEnds: soon, Agent: &Rights{Ends: ago}}},
	} {
		if got := agentLine(c.k, now).State; got != c.want {
			t.Errorf("%s: state %q, want %q", c.name, got, c.want)
		}
	}
}
