package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestAgent returns an agent whose model gives the scripted answers in order.
// Each answer is a whole response body. Requests are saved to *sent.
func newTestAgent(t *testing.T, allow bool, answers ...string) (a *Agent, sent *[]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	sent = &[]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages json.RawMessage }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		*sent = append(*sent, string(body.Messages))
		if len(*sent) > len(answers) {
			t.Error("more model calls than expected")
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write([]byte(answers[len(*sent)-1]))
	}))
	t.Cleanup(server.Close)
	return &Agent{
		model:    &Model{URL: server.URL},
		settings: Settings{MaxSteps: 5, CompactAt: 1000},
		tools:    defaultTools(),
		approve:  func(context.Context, string, string) bool { return allow },
		print:    func(string) {},
	}, sent
}

func callAnswer(tool string, args map[string]string) string {
	arguments, _ := json.Marshal(args)
	quoted, _ := json.Marshal(string(arguments))
	return `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"reasoning":"keep me",
		"tool_calls":[{"id":"call_1","type":"function","function":{"name":"` + tool + `","arguments":` + string(quoted) + `}}]}}]}`
}

const doneAnswer = `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`

func TestLoopRunsToolAndSendsResultBack(t *testing.T) {
	a, sent := newTestAgent(t, true, callAnswer("write", map[string]string{"path": "a/b.txt", "content": "hi"}), doneAnswer)
	if err := a.Run(t.Context(), "make a file"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile("a/b.txt"); string(data) != "hi" {
		t.Errorf("file content = %q", data)
	}
	second := (*sent)[1]
	for _, want := range []string{"make a file", "keep me", `"tool_call_id":"call_1"`, `"content":"ok"`} {
		if !strings.Contains(second, want) {
			t.Errorf("second request lacks %s:\n%s", want, second)
		}
	}
}

func TestDeniedToolDoesNotRun(t *testing.T) {
	a, sent := newTestAgent(t, false, callAnswer("bash", map[string]string{"command": "touch ran"}), doneAnswer)
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("ran"); err == nil {
		t.Error("the command ran")
	}
	if !strings.Contains((*sent)[1], "did not allow") {
		t.Error("the model was not told")
	}
}

func TestToolErrorsGoBackToTheModel(t *testing.T) {
	for _, answer := range []string{
		callAnswer("nope", nil),
		callAnswer("bash", map[string]string{"cmd": "ls"}),
		callAnswer("read", map[string]string{"path": "missing.txt"}),
	} {
		a, sent := newTestAgent(t, true, answer, doneAnswer)
		if err := a.Run(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains((*sent)[1], "error: ") {
			t.Errorf("no error in %s", (*sent)[1])
		}
	}
}

func TestErrorInsideStatus200(t *testing.T) {
	a, _ := newTestAgent(t, true, `{"error":{"code":429,"message":"slow down"}}`)
	if err := a.Run(t.Context(), "go"); err == nil || !strings.Contains(err.Error(), "slow down") {
		t.Errorf("err = %v", err)
	}
}

func TestEditNeedsExactlyOneMatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	os.WriteFile(path, []byte("one two two"), 0o600)
	if editFile(path, "two", "x") == nil || editFile(path, "none", "x") == nil || editFile(path, "", "x") == nil {
		t.Error("a bad edit was accepted")
	}
	if err := editFile(path, "one", "1"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "1 two two" {
		t.Errorf("content = %q", data)
	}
}

func TestInsideWorkdir(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, nil, 0o600)
	t.Chdir(t.TempDir())
	os.WriteFile("ok", nil, 0o600)
	os.Symlink(outside, "link")
	for path, want := range map[string]bool{"ok": true, "link": false, outside: false, "../x": false} {
		if got := insideWorkdir(path); got != want {
			t.Errorf("insideWorkdir(%q) = %v", path, got)
		}
	}
}

func TestShowPrintsTheAPICalls(t *testing.T) {
	a, _ := newTestAgent(t, true, callAnswer("bash", map[string]string{"command": "echo a && echo b"}), doneAnswer)
	a.model.Key = "top-secret"
	var shown strings.Builder
	a.model.Show = func(text string) { shown.WriteString(text) }
	if err := a.Run(t.Context(), "this && that"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"REQUEST 1", "RESPONSE 1", "REQUEST 2", "RESPONSE 2", "this && that", `"content": "a\nb\n"`} {
		if !strings.Contains(shown.String(), want) {
			t.Errorf("%s is not shown", want)
		}
	}
	if strings.Contains(shown.String(), "top-secret") {
		t.Error("the key is shown")
	}
}
