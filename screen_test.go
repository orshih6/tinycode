package main

import (
	"strings"
	"testing"
)

func TestCollapse(t *testing.T) {
	if got := collapse("a\nb\nc", ""); got != "a\nb\nc" {
		t.Errorf("a short text changed: %q", got)
	}
	if got := collapse("a\nb\nc\nd\ne", "/expand 2"); got != "a\nb\nc\n… +2 lines · /expand 2" {
		t.Errorf("got %q", got)
	}
	if got := collapse(strings.Repeat("я", 200), ""); got != strings.Repeat("я", previewWidth)+"…" {
		t.Errorf("got %q", got)
	}
}

func TestScreenIsShortButModelSeesEverything(t *testing.T) {
	a, sent := newTestAgent(t, true, callAnswer("bash", map[string]string{"command": "seq 1 9"}), doneAnswer)
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if s := screenText(a); !strings.Contains(s, "… +6 lines · /expand 1") || strings.Contains(s, " 4\n") {
		t.Errorf("screen:\n%s", s)
	}
	if !strings.Contains((*sent)[1], `8\n9\n`) {
		t.Error("the model did not get the full output")
	}
	if full := a.runs[0].full(1); !strings.Contains(full, "seq 1 9") || !strings.HasSuffix(full, "8\n9") {
		t.Errorf("full view:\n%s", full)
	}
}

func TestUserSeesAllBeforeSayingYes(t *testing.T) {
	long := "echo start " + strings.Repeat("x", 150) + "\n1\n2\n3\n4\nrm -rf hidden\x1b[2K"
	a, _ := newTestAgent(t, false, callAnswer("bash", map[string]string{"command": long}), doneAnswer)
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	s := screenText(a)
	if !strings.Contains(s, "rm -rf hidden") || !strings.Contains(s, strings.Repeat("x", 150)) {
		t.Errorf("a part of the command is hidden:\n%s", s)
	}
	if strings.Contains(s, "\x1b") {
		t.Error("escape codes from the model reached the terminal")
	}
}
