package main

import (
	"strings"
	"testing"

	"slices"
)

// typeKeys gives raw bytes to an editor, as a terminal would.
func typeKeys(t *testing.T, e *Editor, data string) outcome {
	t.Helper()
	pending, result := []byte(data), typing
	for len(pending) > 0 && result == typing {
		key, size := nextKey(pending)
		if size == 0 {
			t.Fatalf("a key is not finished: %q", pending)
		}
		pending = pending[size:]
		result = e.press(key)
	}
	return result
}

func newEditor(history ...string) *Editor {
	return &Editor{
		prompt: Prompt{Text: "> ", Commands: commands}, screen: newScreen(&strings.Builder{}, false),
		width: 40, height: 20, history: history, at: len(history),
	}
}

func TestEditorKeys(t *testing.T) {
	const up, down, left = "\x1b[A", "\x1b[B", "\x1b[D"
	for _, c := range []struct{ keys, want string }{
		{"helo" + left + "l", "hello"},
		{"сайн" + "\x7f", "сай"},
		{"one two\x17three", "one three"},
		{"abc\x01X\x05Y", "XabcY"},
		{"abc" + left + "\x15", "c"},
		{"abc\x1b[3~\x1b[99;5u", "abc"}, // delete at the end, and an unknown key
		{up, "newer"},
		{up + up + up, "older"},
		{"draft" + up + up + down + down, "draft"},
		{"\x1b[200~two\r\nlines\n\x1b[201~", "two\nlines"},
		{"/und\t", "/undo "},
		{"/re\t", "/rewind "},
		{"/re" + down + "\t", "/resume "},
		{"/re" + up + "\t", "/resume "}, // around the end; "/expand" etc. do not have "re"
	} {
		e := newEditor("older", "newer")
		if typeKeys(t, e, c.keys); string(e.text) != c.want {
			t.Errorf("%q gives %q, want %q", c.keys, string(e.text), c.want)
		}
	}
	for keys, want := range map[string]string{
		"/re\r":       "/rewind", // Enter runs the chosen command
		"/re\x1b":     "",        // see below
		"/rewind 2\r": "/rewind 2",
		"/usr/bin\r":  "/usr/bin",
		"/zzz\r":      "/zzz",
		"hi /re\r":    "hi /re",
	} {
		e := newEditor()
		if got := typeKeys(t, e, keys); want != "" && (got != submitted || string(e.text) != want) {
			t.Errorf("%q sends %q", keys, string(e.text))
		}
		if want == "" { // Esc closes the list, so Enter sends what is typed
			if typeKeys(t, e, "\r"); string(e.text) != "/re" {
				t.Errorf("after Esc it sends %q", string(e.text))
			}
		}
	}
	if typeKeys(t, newEditor(), "\x04") != ended {
		t.Error("Ctrl-D does not end the input")
	}
}

func TestAnswerWithOneKey(t *testing.T) {
	for keys, want := range map[string]outcome{"y": submitted, "N": submitted, "x": typing, "xy": typing, "\r": submitted} {
		e := newEditor()
		e.prompt = Prompt{Text: "Allow? ", Keys: "yn", Erase: true}
		if got := typeKeys(t, e, keys); got != want {
			t.Errorf("%q gives %v", keys, got)
		}
	}
}

func TestFileList(t *testing.T) {
	files := []string{"docs/main.md", "main.go", "remain.txt", "x/other.go"}
	for _, c := range []struct {
		keys, want string
		sent       bool
	}{
		{"see @main.g\r", "see @main.go ", false}, // Enter first chooses the file
		{"see @main.g\r\r", "see @main.go ", true},
		{"see @main.go\r", "see @main.go", true}, // the full name is there already
		{"/plan fix @oth\t", "/plan fix @x/other.go ", false},
		{"/plan fix @oth\r", "/plan fix @x/other.go ", false},
		{"@main\x1b[B\x1b[B\t", "@remain.txt ", false},
		{"me@example.com\r", "me@example.com", true},
		{"@nothing\r", "@nothing", true},
	} {
		e := newEditor()
		e.prompt.Files = func() []string { return files }
		if got := typeKeys(t, e, c.keys); string(e.text) != c.want || (got == submitted) != c.sent {
			t.Errorf("%q gives %q, sent %v", c.keys, string(e.text), got == submitted)
		}
	}
}

func TestKeysThatArriveInPieces(t *testing.T) {
	for _, half := range []string{"\x1b[", "\x1b[1;", "\x1b[200~text", "\xd1"} {
		if _, size := nextKey([]byte(half)); size != 0 {
			t.Errorf("%q was used too early", half)
		}
	}
}

func TestCommandList(t *testing.T) {
	e := newEditor()
	typeKeys(t, e, "/")
	if list := e.list(6); len(list) != 6 || !strings.Contains(list[0], "❯ /help") || !strings.Contains(list[5], "more") {
		t.Errorf("list:\n%s", strings.Join(list, "\n"))
	}
	typeKeys(t, e, strings.Repeat("\x1b[B", 7)) // the list moves with the choice
	if list := strings.Join(e.list(6), "\n"); !strings.Contains(list, "❯ "+commands[7].Name) {
		t.Errorf("list:\n%s", list)
	}
	for _, line := range e.list(20) {
		if len([]rune(line)) >= e.width {
			t.Errorf("too long: %q", line)
		}
	}
	typeKeys(t, e, "zz")
	if list := e.list(6); len(list) != 1 || !strings.Contains(list[0], "No command matches") {
		t.Errorf("list: %q", list)
	}
}

func TestSkillsAreInTheList(t *testing.T) {
	a := &Agent{skills: []Skill{{Name: "release", Description: "Make a release"}, {Name: "undo", Description: "hidden"}}}
	names := []string{}
	for _, c := range matchCommands(a.commands(), "/") {
		names = append(names, c.Name)
	}
	if !slices.Contains(names, "/release") || len(names) != len(commands)+1 {
		t.Errorf("names: %v", names)
	}
	if !strings.Contains(a.help(), "/release [text]") {
		t.Error("/help does not show the skill")
	}
}

func TestTextLongerThanTheWindow(t *testing.T) {
	var b strings.Builder
	e := newEditor()
	e.screen = newScreen(&b, false)
	e.width, e.height = 10, 5
	e.set(strings.Repeat("x", 200))
	e.draw()
	if rows := strings.Count(b.String(), "\r\n") + 1; rows > e.height-1 {
		t.Errorf("%d rows in a window of %d", rows, e.height)
	}
	b.Reset()
	e.finish()
	if got := strings.Count(b.String(), "x"); got != 200 {
		t.Errorf("only %d of 200 characters are left on the screen", got)
	}
}
