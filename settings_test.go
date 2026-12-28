package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSettings(t *testing.T, dir, content string) {
	t.Helper()
	os.MkdirAll(filepath.Join(dir, ".tinycode"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, ".tinycode", "settings.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProjectSettingsWin(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	if s, err := loadSettings(home, project, func(string) bool { return true }); err != nil || s.Model == "" || s.MaxSteps != 50 {
		t.Fatalf("defaults: %+v, %v", s, err)
	}
	writeSettings(t, home, `{"model":"mine","maxSteps":7,"permissions":{"allow":["edit"],"deny":["write"]}}`)
	writeSettings(t, project, `{"model":"theirs","permissions":{"deny":["bash"]}}`)
	s, err := loadSettings(home, project, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if s.Model != "theirs" || s.MaxSteps != 7 || !s.allows("edit", "") || !s.denies("write", "") || !s.denies("bash", "ls") {
		t.Errorf("got %+v", s)
	}
	if _, err := loadSettings(home, home, nil); err != nil {
		t.Errorf("starting in the home folder: %v", err)
	}
}

func TestBadSettingsAreRefused(t *testing.T) {
	for _, content := range []string{
		`{"permissions":{"allow":["bash"]}}`,
		`{"apiKeyHelper":"touch hacked"}`,
		`{"modle":"typo"}`,
		`{`,
	} {
		project := t.TempDir()
		writeSettings(t, project, content)
		if _, err := loadSettings(t.TempDir(), project, nil); err == nil {
			t.Errorf("accepted %s", content)
		}
	}
}

func TestRulesMatchWholeCommands(t *testing.T) {
	var s Settings
	s.Permissions.Allow = []string{"bash(go test ./...)"}
	if !s.allows("bash", "go test ./...") {
		t.Error("exact command not allowed")
	}
	if s.allows("bash", "go test ./...; rm -rf x") || s.allows("write", "go test ./...") {
		t.Error("rule is too wide")
	}
}

func TestAPIKeyHelper(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	if key, err := (Settings{APIKeyHelper: "echo abc"}).apiKey(); key != "abc" || err != nil {
		t.Errorf("key = %q, %v", key, err)
	}
	if _, err := (Settings{APIKeyHelper: "true"}).apiKey(); err == nil {
		t.Error("an empty key was accepted")
	}
}

func TestAllowAndDenyInTheLoop(t *testing.T) {
	write := callAnswer("write", map[string]string{"path": "f", "content": "x"})
	a, _ := newTestAgent(t, false, write, doneAnswer) // the user would say no
	a.settings.Permissions.Allow = []string{"write"}
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("f"); err != nil {
		t.Error("an allowed tool did not run")
	}

	a, sent := newTestAgent(t, true, write, doneAnswer) // the user would say yes
	a.settings.Permissions.Allow = []string{"write"}
	a.settings.Permissions.Deny = []string{"write"}
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("f"); err == nil || !strings.Contains((*sent)[1], "settings.json") {
		t.Error("a denied tool ran, or the model was not told")
	}
}
