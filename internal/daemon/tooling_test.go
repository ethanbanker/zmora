package daemon

import (
	"strings"
	"testing"

	"zmora/internal/core"
)

func TestToolCatalogue(t *testing.T) {
	e := &Engine{}
	task := core.Task{Tier: core.TierOrchestrator, Spec: core.Spec{Chat: true, Trusted: true,
		Capabilities: []string{"read", "work", "external-read", "external-write", "memory"}}}
	all := e.toolCatalogue(task, "")
	for _, want := range []string{"file_read", "web_search", "weather", "tool_catalogue", "delegate", "connect_account", "plugin_write"} {
		if !strings.Contains(all, want) {
			t.Errorf("catalogue lacks %s", want)
		}
	}
	one := e.toolCatalogue(task, "weather")
	if !strings.Contains(one, "weather —") || strings.Contains(one, "file_read —") {
		t.Errorf("filtered catalogue wrong:\n%s", one)
	}
}

func TestWeatherWords(t *testing.T) {
	if weatherWords(0) != "clear" || weatherWords(61) != "rain" || weatherWords(95) != "thunderstorms" {
		t.Fatal("weather words wrong")
	}
}
