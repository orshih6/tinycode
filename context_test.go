package main

import (
	"os"
	"strings"
	"testing"
)

const summaryAnswer = `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"THE SUMMARY"}}],"usage":{"total_tokens":50}}`

func TestCompactsInTheMiddleOfATask(t *testing.T) {
	big := strings.Replace(callAnswer("bash", map[string]string{"command": "echo old-output"}), `{"choices"`, `{"usage":{"total_tokens":5000},"choices"`, 1)
	a, sent := newTestAgent(t, true, big, summaryAnswer, doneAnswer)
	a.add(Message{Role: "system", Content: "THE SYSTEM PROMPT"})
	if err := a.Run(t.Context(), "my exact request"); err != nil {
		t.Fatal(err)
	}
	if len(*sent) != 3 {
		t.Fatalf("%d calls, want 3", len(*sent))
	}
	if !strings.Contains((*sent)[1], "old-output") {
		t.Error("the summary was made without the tool result")
	}
	last := (*sent)[2]
	for _, want := range []string{"THE SYSTEM PROMPT", "THE SUMMARY", "my exact request"} {
		if !strings.Contains(last, want) {
			t.Errorf("%q was lost: %s", want, last)
		}
	}
	if strings.Index(last, "THE SUMMARY") < strings.Index(last, "my exact request") {
		t.Error("the request comes last, which makes the model start it again")
	}
	if strings.Contains(last, "old-output") {
		t.Error("old messages were still sent")
	}
}

func TestFailedCompactionKeepsTheMessages(t *testing.T) {
	a, _ := newTestAgent(t, true, `{"error":{"message":"no"}}`)
	for _, text := range []string{"one", "two", "three"} {
		a.add(Message{Role: "user", Content: text})
	}
	if err := a.compact(t.Context()); err == nil || len(a.messages) != 3 {
		t.Errorf("err = %v, %d messages", err, len(a.messages))
	}
}

func TestMemoryIsInTheNextSystemPrompt(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("AGENTS.md", []byte("project rule"), 0o600)
	for _, fact := range []string{"uses\ntabs", "likes tests"} {
		if err := remember(fact); err != nil {
			t.Fatal(err)
		}
	}
	prompt, err := buildSystemPrompt()
	if err != nil || !strings.Contains(prompt, "project rule") || !strings.Contains(prompt, "- uses tabs\n- likes tests\n") {
		t.Errorf("%v\n%s", err, prompt)
	}
}
