package main

import (
	"strings"
	"testing"
)

func TestCollapse(t *testing.T) {
	if got := collapse("a\nb\nc", ""); got != "a\nb\nc" {
		t.Errorf("a short text changed: %q", got)
	}
	if got := collapse("a\nb\nc\nd\ne", "call 2"); got != "a\nb\nc\n… +2 lines · call 2" {
		t.Errorf("got %q", got)
	}
	if got := collapse(strings.Repeat("я", 200), ""); got != strings.Repeat("я", previewWidth)+"…" {
		t.Errorf("got %q", got)
	}
}

func TestScreenIsShortButModelSeesEverything(t *testing.T) {
	a, sent := newTestAgent(t, true, callAnswer("bash", map[string]string{"command": "seq 1 9"}), doneAnswer)
	var screen strings.Builder
	a.print = func(text string) { screen.WriteString(text + "\n") }
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if s := screen.String(); !strings.Contains(s, "… +6 lines · call 1") || strings.Contains(s, "9\n") {
		t.Errorf("screen:\n%s", s)
	}
	if !strings.Contains((*sent)[1], `8\n9\n`) {
		t.Error("the model did not get the full output")
	}
	if full := a.runs[0].full(1); !strings.Contains(full, "seq 1 9") || !strings.HasSuffix(full, "8\n9") {
		t.Errorf("full view:\n%s", full)
	}
}
