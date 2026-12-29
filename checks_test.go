package main

import (
	"strings"
	"testing"
	"time"
)

func TestStopHookSendsTheModelBack(t *testing.T) {
	write := func(text string) string {
		return callAnswer("write", map[string]string{"path": "f", "content": text})
	}
	check := Hook{Tools: []string{"write"}, Command: `echo x >> runs; grep -q good f || { echo "f is not good"; exit 1; }`}

	a, sent := newTestAgent(t, true, write("bad"), doneAnswer, write("good"), doneAnswer, doneAnswer)
	a.settings.Hooks.Stop = []Hook{check}
	if err := a.Run(t.Context(), "go"); err != nil || len(*sent) != 4 {
		t.Fatalf("%v after %d calls", err, len(*sent))
	}
	if !strings.Contains((*sent)[2], "f is not good") {
		t.Error("the model does not see the problem")
	}
	if err := a.Run(t.Context(), "only a question"); err != nil || content("runs") != "x\nx\n" {
		t.Errorf("%v; the hook ran without a change: %q", err, content("runs"))
	}

	// A problem that nobody can fix must not cost money for ever.
	a, sent = newTestAgent(t, true, write("bad"), doneAnswer, doneAnswer, doneAnswer, doneAnswer)
	a.settings.MaxSteps = 50
	a.settings.Hooks.Stop = []Hook{check}
	if err := a.Run(t.Context(), "go"); err == nil || !strings.Contains(err.Error(), "f is not good") || len(*sent) != 5 {
		t.Errorf("%v after %d calls", err, len(*sent))
	}
}

func TestStopHookAndHelpers(t *testing.T) {
	a, _ := newTestAgent(t, true,
		callAnswer("agent", map[string]string{"task": "write it", "helper": "writer"}),
		callAnswer("write", map[string]string{"path": "f", "content": "x"}), doneAnswer, // the helper
		doneAnswer)
	a.helpers = []Helper{{Name: "writer", Tools: []string{"write"}}}
	a.tools = allTools(a)
	a.settings.Hooks.Stop = []Hook{{Tools: []string{"write"}, Command: "echo x >> runs"}}
	if err := a.Run(t.Context(), "go"); err != nil || content("runs") != "x\n" {
		t.Errorf("%v; it must run once, for the main agent: %q", err, content("runs"))
	}
}

func TestModelHearsThatAJobHasEnded(t *testing.T) {
	a, sent := newTestAgent(t, true,
		callAnswer("bash", map[string]string{"command": "while [ ! -f go ]; do sleep 0.05; done; exit 3", "background": "true"}),
		doneAnswer, doneAnswer, doneAnswer)
	if err := a.Run(t.Context(), "start it"); err != nil || strings.Contains((*sent)[1], "has ended") {
		t.Fatal(err, (*sent)[1])
	}
	put(t, "go", "")
	select {
	case <-a.jobs.list[0].done:
	case <-time.After(10 * time.Second):
		t.Fatal("the job did not end")
	}
	for range 2 {
		if err := a.Run(t.Context(), "next"); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count((*sent)[3], "job 1 has ended (exit status 3)"); n != 1 || !strings.Contains((*sent)[2], "has ended") {
		t.Errorf("the model was told %d times", n)
	}

	// The model has already seen the end of this one in the result.
	a, sent = newTestAgent(t, true, callAnswer("bash", map[string]string{"command": "exit 3", "background": "true"}), doneAnswer)
	if err := a.Run(t.Context(), "start it"); err != nil || strings.Count((*sent)[1], "has ended") != 1 {
		t.Error(err, (*sent)[1])
	}
}

func TestWebSearch(t *testing.T) {
	found := `data: {"choices":[{"delta":{"content":"Go 1.27 is out.","annotations":[{"type":"url_citation","url_citation":{"url":"https://go.dev/doc","title":"Go","start_index":0}}]}}]}

data: {"choices":[{"delta":{"annotations":[{"type":"url_citation","url_citation":{"url":"https://go.dev/doc","title":"Go","start_index":9}}]},"finish_reason":"stop"}],"usage":{"prompt_tokens":9000,"cost":0.25}}
`
	search := callAnswer("websearch", map[string]string{"query": "newest go"})
	a, sent := newTestAgent(t, true, search, found, doneAnswer, search, doneAnswer, doneAnswer)
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*sent)[1], "newest go") || strings.Contains((*sent)[1], "THE SYSTEM PROMPT") {
		t.Errorf("the search must get only the question: %s", (*sent)[1])
	}
	if last := (*sent)[2]; !strings.Contains(last, "Go 1.27 is out.") || strings.Count(last, "https://go.dev/doc") != 1 {
		t.Errorf("result: %s", last)
	}
	if a.model.Context > 100 || a.model.Meter.Cost() != 0.75 {
		t.Errorf("context %d, cost %v", a.model.Context, a.model.Meter.Cost())
	}
	// An answer without pages comes from the model's memory.
	if err := a.Run(t.Context(), "again"); err != nil || !strings.Contains((*sent)[5], "the search found no pages") {
		t.Errorf("%v, %s", err, (*sent)[5])
	}
	if (Sandbox{Enabled: true}).check("websearch", nil) == nil {
		t.Error("a sandbox without network must not search")
	}
}

func TestCacheIsAskedForOnlyWhereNeeded(t *testing.T) {
	for name, want := range map[string]bool{"anthropic/claude-x": true, "~anthropic/claude-latest": true, "deepseek/x": false} {
		body, err := toJSON(Request{Model: name, CacheControl: cacheFor(name)})
		if err != nil || strings.Contains(string(body), `"cache_control":{"type":"ephemeral"}`) != want {
			t.Errorf("%s: %s, %v", name, body, err)
		}
	}
}

func TestDeniedToolsAreNotOffered(t *testing.T) {
	a, _ := newTestAgent(t, true)
	a.settings.Permissions.Deny = []string{"websearch", "bash(rm x)"}
	tools := a.settings.offered(a.tools)
	if _, ok := findTool(tools, "websearch"); ok || len(tools) != len(a.tools)-1 {
		t.Errorf("%d of %d tools are offered", len(tools), len(a.tools))
	}
}
