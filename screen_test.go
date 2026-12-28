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

func TestMarkdown(t *testing.T) {
	draw := func(text string, width int) string {
		var out strings.Builder
		m := &Markdown{w: &out, width: width}
		for _, r := range text { // the worst case: one letter at a time
			m.Write(string(r))
		}
		m.Close()
		return out.String()
	}
	plain := strings.NewReplacer(bold, "", dim, "", cyan, "", red, "", green, "", reset, "")
	for _, c := range []struct{ text, want string }{
		{"a **bold** and `code x`.", "a bold and code x.\n"},
		{"## Title here\n\ntext", "Title here\n\ntext\n"},
		{"- one\n- two", "• one\n• two\n"},
		{"- one two three four five six", "• one two three four\n  five six\n"},
		{"10. one two three four five", "10. one two three\n    four five\n"},
		{"```go\nif a  {\n\tb **c**\n}\n```\nend", "  if a  {\n      b **c**\n  }\nend\n"},
		{"``` go x\ncode\n```", "  code\n"},
		{"2**3 * 4 ** 5 a*b", "2**3 * 4 ** 5 a*b\n"},
		{"`**x` y", "**x y\n"},
		{"#include <x>", "#include <x>\n"},
		{"", ""},
	} {
		if got := strings.ReplaceAll(plain.Replace(draw(c.text, 21)), " \n", "\n"); got != c.want {
			t.Errorf("%q\n got %q\nwant %q", c.text, got, c.want)
		}
	}
	if got := draw("**b** `c`", 80); got != bold+"b"+reset+" "+cyan+"c"+reset+"\n" {
		t.Errorf("colors: %q", got)
	}
	if got := draw("```diff\n-a\n+b\n```", 80); !strings.Contains(got, red+"-a") || !strings.Contains(got, green+"+b") {
		t.Errorf("diff: %q", got)
	}
}

func TestProblemIsNeverHidden(t *testing.T) {
	a, _ := newTestAgent(t, true, callAnswer("bash", map[string]string{"command": "seq 1 9; exit 3"}), doneAnswer)
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if s := screenText(a); !strings.Contains(s, "/expand 1") || !strings.Contains(s, "error: exit status 3") {
		t.Errorf("screen:\n%s", s)
	}
}

func TestLongLinesStayInTheirColumn(t *testing.T) {
	var out strings.Builder
	s := newScreen(&out, true)
	long := strings.Repeat("x", 200)
	s.block(s.style(bold, "a longer head")+" ", margin, "", long+" "+strings.Repeat("word ", 30))
	text := colors.ReplaceAllString(out.String(), "")
	if strings.Count(text, "x") != 200 || strings.Count(text, "word ") != 30 || !strings.Contains(text, "\n"+margin+"x") {
		t.Errorf("%q", text)
	}
	for _, row := range strings.Split(text, "\n") {
		if len(row) > s.width() {
			t.Errorf("too long: %q", row)
		}
	}
}

func TestTextBeforeCodeStays(t *testing.T) {
	var b strings.Builder
	m := &Markdown{w: &b, width: 80}
	m.Write("Run this: ```\ngo test\n```\n")
	m.Close()
	if !strings.HasPrefix(b.String(), "Run this: \n") {
		t.Errorf("%q", b.String())
	}
}

func TestUserSeesThatOutputWasCut(t *testing.T) {
	a, _ := newTestAgent(t, true)
	put(t, "big", strings.Repeat(strings.Repeat("x", 99)+"\n", 500))
	summary, err := a.tryTool(t.Context(), a.screen, &ToolRun{Name: "read"}, `{"path":"big"}`)
	if err != nil || !strings.Contains(summary, "500 lines (50 KB; the model gets only") {
		t.Errorf("%q, %v", summary, err)
	}
}
