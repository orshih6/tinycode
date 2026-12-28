package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newTestAgent returns an agent whose model gives the scripted answers in order.
// Requests are saved to *sent, and what the user sees goes to screenText(a).
func newTestAgent(t *testing.T, allow bool, answers ...string) (a *Agent, sent *[]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("HOME", t.TempDir())
	retryWaits = []time.Duration{0, 0, 0}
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
		answer := answers[len(*sent)-1]
		if !strings.HasPrefix(answer, "{") {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	noInput := make(chan string)
	close(noInput)
	screen := newScreen(&strings.Builder{}, false)
	a = &Agent{
		model:    &Model{URL: server.URL, Meter: &Meter{}},
		settings: Settings{MaxSteps: 5, ClearAt: 1000, CompactAt: 1000},
		approver: &Approver{input: &Input{screen: screen, lines: noInput}, yolo: allow},
		screen:   screen,
		jobs:     &Jobs{},
	}
	a.tools = allTools(a)
	a.system = func() (string, error) { return "THE SYSTEM PROMPT", nil }
	return a, sent
}

func screenText(a *Agent) string { return a.screen.w.(*strings.Builder).String() }

// callAnswer is a streamed answer that asks for a tool. The arguments come in two pieces.
func callAnswer(tool string, args map[string]string) string {
	data, _ := json.Marshal(args)
	first, _ := json.Marshal(string(data[:1]))
	second, _ := json.Marshal(string(data[1:]))
	return `data: {"choices":[{"delta":{"reasoning":"keep me","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"` + tool + `","arguments":` + string(first) + `}}]}}]}

data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":` + string(second) + `}}]}}]}

data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}

data: [DONE]
`
}

func textAnswer(text string, tokens int) string {
	quoted, _ := json.Marshal(text)
	return fmt.Sprintf(`: a comment

data: {"choices":[{"delta":{"content":%s}}]}

data: {"choices":[{"delta":{"content":""},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"cost":0.5}}

data: [DONE]
`, quoted, tokens)
}

var doneAnswer = textAnswer("done", 10)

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
	busy := `{"error":{"code":429,"message":"slow down"}}`
	a, _ := newTestAgent(t, true, busy, busy, busy, busy) // one try and three more
	if err := a.Run(t.Context(), "go"); err == nil || !strings.Contains(err.Error(), "slow down") {
		t.Errorf("err = %v", err)
	}
}

func TestEditNeedsExactlyOneMatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	os.WriteFile(path, []byte("one two two"), 0o600)
	a, _ := newTestAgent(t, true)
	edit, _ := findTool(a.tools, "edit")
	try := func(path, old, new string) error {
		_, err := edit.Run(t.Context(), Args{"path": path, "old": old, "new": new})
		return err
	}
	if try(path, "two", "x") == nil || try(path, "none", "x") == nil || try(path, "", "x") == nil || try("missing", "a", "b") == nil {
		t.Error("a bad edit was accepted")
	}
	if err := try(path, "one", "1"); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if data, _ := os.ReadFile(path); string(data) != "1 two two" || info.Mode().Perm() != 0o600 {
		t.Errorf("content = %q, %v", data, info.Mode())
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

func TestStoppedWorkIsMarked(t *testing.T) {
	a, sent := newTestAgent(t, true, callAnswer("bash", map[string]string{"command": "kill -INT $PPID; sleep 5"}), doneAnswer)
	if err := a.ask("long work"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if err := a.ask("something else"); err != nil {
		t.Fatal(err)
	}
	last := (*sent)[1]
	if i := strings.Index(last, "I stopped you here"); i < strings.Index(last, "call_1") || i > strings.Index(last, "something else") {
		t.Errorf("the note is missing or in the wrong place:\n%s", last)
	}
}

func TestMaxCostStopsTheLoop(t *testing.T) {
	a, sent := newTestAgent(t, true, doneAnswer, doneAnswer) // each answer costs $0.5
	a.settings.MaxCost = 0.6
	for range 2 {
		if err := a.Run(t.Context(), "go"); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Run(t.Context(), "go"); err == nil || len(*sent) != 2 {
		t.Errorf("err = %v after %d calls", err, len(*sent))
	}
}
