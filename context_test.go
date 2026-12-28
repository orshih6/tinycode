package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestCompactsInTheMiddleOfATask(t *testing.T) {
	a, sent := newTestAgent(t, true, textAnswer("THE SUMMARY", 50), doneAnswer)
	a.settings.CompactAt = 600
	a.todo = "[x] step one"
	a.add(Message{Role: "system", Content: "an older system prompt"})
	a.add(Message{Role: "user", Content: "old-question " + strings.Repeat("x", 600)})
	a.add(Message{Role: "assistant", Content: "old-answer " + strings.Repeat("x", 600)})
	a.add(Message{Role: "assistant", Content: "recent-answer"})
	a.model.Context = 5000
	if err := a.Run(t.Context(), "my exact request"); err != nil {
		t.Fatal(err)
	}
	if first := (*sent)[0]; !strings.Contains(first, "old-question") || strings.Contains(first, "recent-answer") {
		t.Errorf("the summary must be made from the old part only:\n%s", first)
	}
	last := (*sent)[1]
	for _, want := range []string{"THE SYSTEM PROMPT", "THE SUMMARY", "my exact request", "[x] step one", "recent-answer"} {
		if !strings.Contains(last, want) {
			t.Errorf("%q was lost: %s", want, last)
		}
	}
	if strings.Index(last, "THE SUMMARY") < strings.Index(last, "my exact request") {
		t.Error("the request comes last, which makes the model start it again")
	}
	if strings.Contains(last, "old-question") {
		t.Error("old messages were still sent")
	}
}

func TestRecentMessagesNeverStartWithAToolResult(t *testing.T) {
	a := &Agent{}
	for _, m := range []Message{{Role: "system"}, {Role: "user"}, {Role: "assistant", Content: strings.Repeat("x", 500)}, {Role: "tool"}, {Role: "tool"}} {
		a.add(m)
	}
	if got := a.recentStart(200); got != 5 {
		t.Errorf("start = %d, want 5: a result without its call", got)
	}
	if got := a.recentStart(800); got != 1 {
		t.Errorf("start = %d, want 1", got)
	}
}

func TestFailedCompactionKeepsTheMessages(t *testing.T) {
	a, _ := newTestAgent(t, true, `{"error":{"message":"no"}}`)
	for _, text := range []string{"one", "two", "three"} {
		a.add(Message{Role: "user", Content: text})
	}
	if err := a.compact(t.Context(), 0); err == nil || len(a.messages) != 3 {
		t.Errorf("err = %v, %d messages", err, len(a.messages))
	}
}

func TestClearOldResults(t *testing.T) {
	a, _ := newTestAgent(t, true)
	a.add(Message{Role: "user", Content: "question"})
	for i := range 8 {
		a.messages = append(a.messages, []byte(`{"role":"assistant","reasoning_details":[{"signature":"s"}],"tool_calls":[]}`))
		a.add(Message{Role: "tool", ToolCallID: fmt.Sprint("call_", i), Content: strings.Repeat("x", 1000)})
	}
	a.model.Context = 2000
	a.clearOldResults()
	all := ""
	for _, raw := range a.messages {
		all += string(raw)
	}
	if n := strings.Count(all, removedNote); n != 3 {
		t.Errorf("%d results removed, want 3", n)
	}
	if len(a.messages) != 17 || !strings.Contains(all, "call_0") {
		t.Error("the calls themselves must stay")
	}
	// The first call comes before the first change, so its reasoning is still valid.
	if n := strings.Count(all, "signature"); n != 1 {
		t.Errorf("%d signatures left, want 1", n)
	}
	if a.model.Context >= 2000 {
		t.Error("the context size was not made smaller")
	}
}

func TestMemoryIsInTheNextSystemPrompt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	os.WriteFile("AGENTS.md", []byte("project rule"), 0o600)
	home, _ := os.UserHomeDir()
	os.MkdirAll(home+"/.tinycode", 0o755)
	os.WriteFile(home+"/.tinycode/AGENTS.md", []byte("my own rule"), 0o600)
	for _, fact := range []string{"uses\ntabs", "likes tests"} {
		if err := remember(fact); err != nil {
			t.Fatal(err)
		}
	}
	prompt, err := buildSystemPrompt()
	if err != nil || !strings.Contains(prompt, "my own rule") || !strings.Contains(prompt, "project rule") || !strings.Contains(prompt, "- uses tabs\n- likes tests\n") {
		t.Errorf("%v\n%s", err, prompt)
	}
}
