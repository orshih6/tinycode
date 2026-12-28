package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// Input reads what you type. Normally a terminal gives a program only finished
// lines, so it could not show anything while you type. So here we turn that off,
// get every key at once, and draw the line and the list of commands ourselves.
//
// When stdin is not a terminal, for example in a script, it reads normal lines.
type Input struct {
	screen  *Screen
	lines   <-chan string // not a terminal
	keys    <-chan []byte // a terminal
	pending []byte        // keys that nobody has used yet
	history []string
	before  string // the terminal's own settings, while we have changed them
}

// Prompt is one question to the user.
type Prompt struct {
	Text, Color string
	TypeColor   string          // for what the user types
	Commands    []Command       // shown in a list after "/"
	Files       func() []string // shown in a list after "@"
	Keys        string          // these keys answer at once, without Enter
	Erase       bool            // remove the question after the answer
	Fresh       bool            // ignore keys from before the question: nobody can say yes too early
}

func newInput(screen *Screen) *Input {
	in := &Input{screen: screen}
	if isCharDevice(os.Stdin) && isCharDevice(os.Stdout) && os.Getenv("TERM") != "dumb" {
		if _, err := stty("-g"); err == nil {
			in.keys = readKeys()
			return in
		}
	}
	in.lines = readLines()
	return in
}

// Line asks and waits for one line. It returns false at the end of the input, and
// when ctx ends; then the text so far is returned too.
func (in *Input) Line(ctx context.Context, p Prompt) (string, bool) {
	if in.keys == nil {
		fmt.Fprint(in.screen.w, in.screen.style(p.Color, p.Text))
		select {
		case <-ctx.Done():
			fmt.Fprintln(in.screen.w)
			return "", false
		case line, ok := <-in.lines:
			return line, ok
		}
	}

	before, err := stty("-g")
	if err != nil {
		return "", false
	}
	// -icanon: do not wait for Enter. -echo: we draw the keys. Ctrl-C stays a signal.
	if _, err := stty("-icanon", "-echo", "-iexten", "-ixon", "min", "1", "time", "0", "susp", "undef"); err != nil {
		return "", false
	}
	in.before = before
	defer in.restore()
	fmt.Fprint(in.screen.w, "\x1b[?2004h") // mark pasted text, so that its line ends are not "Enter"
	defer fmt.Fprint(in.screen.w, "\x1b[?2004l")
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)

	if p.Fresh {
		in.forgetKeys()
	}
	e := &Editor{prompt: p, screen: in.screen, history: in.history, at: len(in.history)}
	e.height, e.width = terminalSize()
	for {
		for {
			key, size := nextKey(in.pending)
			if size == 0 {
				break
			}
			in.pending = in.pending[size:]
			switch e.press(key) {
			case submitted:
				text := string(e.text)
				e.finish()
				if p.Commands != nil && strings.TrimSpace(text) != "" {
					in.history = append(in.history, text)
				}
				return text, true
			case ended:
				e.finish()
				return "", false
			}
		}
		e.draw()
		select {
		case <-ctx.Done():
			if p.Commands != nil && len(e.text) > 0 {
				e.prompt.Erase = true // Ctrl-C clears what you typed; do not let it look like it was sent
			}
			e.finish()
			return string(e.text), false
		case <-resized:
			e.height, e.width = terminalSize()
		case keys, ok := <-in.keys:
			if !ok {
				e.finish()
				return "", false
			}
			in.pending = append(in.pending, keys...)
			if string(in.pending) == "\x1b" { // Esc, or the first byte of an arrow key?
				select {
				case keys := <-in.keys:
					in.pending = append(in.pending, keys...)
				case <-time.After(30 * time.Millisecond):
				}
			}
		}
	}
}

// restore gives the terminal back as it was.
func (in *Input) restore() {
	if in.before != "" {
		_, _ = stty(in.before)
	}
}

func (in *Input) forgetKeys() {
	in.pending = nil
	for {
		select {
		case _, ok := <-in.keys:
			if !ok {
				return
			}
		case <-time.After(30 * time.Millisecond):
			return
		}
	}
}

// Editor is one line while it is being typed.
type Editor struct {
	prompt        Prompt
	screen        *Screen
	width, height int

	text     []rune
	cursor   int
	selected int  // in the list of commands
	closed   bool // Esc has closed the list
	history  []string
	at       int    // place in the history; its end is the new line
	draft    []rune // the new line, while you look at older ones
	row      int    // where the cursor is, counted from the first row
	files    []string
}

type outcome int

const (
	typing outcome = iota
	submitted
	ended
)

// press changes the line. Everything the keys can do is here.
func (e *Editor) press(k Key) outcome {
	matches, open := e.matches()
	switch k.Name {
	case "":
		first := len(e.text) == 0
		e.replace(e.cursor, e.cursor, []rune(k.Text))
		if first && len(k.Text) == 1 && strings.Contains(e.prompt.Keys, strings.ToLower(k.Text)) {
			return submitted
		}
	case "enter":
		if open && len(matches) > 0 {
			_, word := e.word()
			if strings.HasPrefix(word, "@") && word != matches[e.selected].Name {
				e.choose(matches[e.selected]) // a file is only a part of the line
				return typing
			}
			if strings.HasPrefix(word, "/") {
				e.set(matches[e.selected].Name)
			}
		}
		e.closed = true
		return submitted
	case "tab":
		if open && len(matches) > 0 {
			e.choose(matches[e.selected])
		}
	case "escape":
		e.closed = true
	case "up", "down":
		step := 1
		if k.Name == "up" {
			step = -1
		}
		if open && len(matches) > 0 {
			e.selected = (e.selected + step + len(matches)) % len(matches)
		} else {
			e.browse(step)
		}
	case "left":
		e.cursor = max(0, e.cursor-1)
	case "right":
		e.cursor = min(len(e.text), e.cursor+1)
	case "word-left":
		e.cursor = e.wordStart()
	case "word-right":
		for e.cursor < len(e.text) && e.text[e.cursor] == ' ' {
			e.cursor++
		}
		for e.cursor < len(e.text) && e.text[e.cursor] != ' ' {
			e.cursor++
		}
	case "home":
		e.cursor = 0
	case "end":
		e.cursor = len(e.text)
	case "backspace":
		e.replace(max(0, e.cursor-1), e.cursor, nil)
	case "delete":
		e.replace(e.cursor, min(len(e.text), e.cursor+1), nil)
	case "ctrl-d":
		if len(e.text) == 0 {
			return ended
		}
		e.replace(e.cursor, min(len(e.text), e.cursor+1), nil)
	case "ctrl-u":
		e.replace(0, e.cursor, nil)
	case "ctrl-k":
		e.replace(e.cursor, len(e.text), nil)
	case "ctrl-w":
		e.replace(e.wordStart(), e.cursor, nil)
	}
	return typing
}

func (e *Editor) wordStart() int {
	i := e.cursor
	for i > 0 && e.text[i-1] == ' ' {
		i--
	}
	for i > 0 && e.text[i-1] != ' ' {
		i--
	}
	return i
}

// replace puts text in the place of the runes from start to end.
func (e *Editor) replace(start, end int, text []rune) {
	e.text = slices.Replace(e.text, start, end, text...)
	e.cursor = start + len(text)
	e.selected, e.closed = 0, false
}

// choose puts the name in the place of what you have typed of it.
func (e *Editor) choose(c Command) {
	start, _ := e.word()
	e.replace(start, e.cursor, []rune(c.Name+" "))
}

// word returns the word before the cursor and where it starts.
func (e *Editor) word() (int, string) {
	start := e.cursor
	for start > 0 && e.text[start-1] != ' ' && e.text[start-1] != '\n' {
		start--
	}
	return start, string(e.text[start:e.cursor])
}

func (e *Editor) set(text string) {
	e.replace(0, len(e.text), []rune(text))
}

// browse goes to an older (-1) or newer (+1) line of the history.
func (e *Editor) browse(step int) {
	next := e.at + step
	if next < 0 || next > len(e.history) {
		return
	}
	if e.at == len(e.history) {
		e.draft = slices.Clone(e.text)
	}
	e.at = next
	if next == len(e.history) {
		e.set(string(e.draft))
	} else {
		e.set(e.history[next])
	}
	e.closed = true // or the arrows would move in the list from now on
}

// matches returns the commands for the list, and whether the list is open.
func (e *Editor) matches() ([]Command, bool) {
	text := string(e.text)
	if _, word := e.word(); !e.closed && e.prompt.Files != nil && strings.HasPrefix(word, "@") {
		if e.files == nil {
			e.files = e.prompt.Files()
		}
		found := matchFiles(e.files, word[1:])
		return found, len(found) > 0
	}
	if e.closed || e.prompt.Commands == nil || !strings.HasPrefix(text, "/") || strings.ContainsAny(text[1:], "/ \n") {
		return nil, false
	}
	return matchCommands(e.prompt.Commands, text), true
}

// matchCommands puts the exact name first, then names that start with the text,
// and then names that have it somewhere inside.
func matchCommands(commands []Command, text string) []Command {
	word := strings.ToLower(strings.TrimPrefix(text, "/"))
	groups := make([][]Command, 3)
	for _, c := range commands {
		name := strings.TrimPrefix(c.Name, "/")
		switch {
		case name == word:
			groups[0] = append(groups[0], c)
		case strings.HasPrefix(name, word):
			groups[1] = append(groups[1], c)
		case strings.Contains(name, word):
			groups[2] = append(groups[2], c)
		}
	}
	return slices.Concat(groups...)
}

// matchFiles puts files whose own name starts with the text first, then paths
// that have it somewhere inside.
func matchFiles(files []string, text string) []Command {
	text = strings.ToLower(text)
	var first, second []Command
	for _, file := range files {
		path := strings.ToLower(file)
		switch {
		case strings.HasPrefix(path[strings.LastIndex(path, "/")+1:], text) || strings.HasPrefix(path, text):
			first = append(first, Command{Name: "@" + file})
		case strings.Contains(path, text):
			second = append(second, Command{Name: "@" + file})
		}
	}
	return append(first, second...)
}

// nameWidth is the width of the column with the names.
func nameWidth(commands []Command) int {
	width := 0
	for _, c := range commands {
		width = max(width, len(c.Name+" "+c.Args))
	}
	return width
}

// draw removes the old line and list and prints them again. Then it moves the
// cursor back to its place in the line.
func (e *Editor) draw() {
	// First make the rows, because a long text can have more of them than the window.
	rows, column := []string{""}, 0
	part := "" // of the row, in one color
	flush := func(color string) {
		rows[len(rows)-1] += e.screen.style(color, part)
		part = ""
	}
	put := func(r rune, color string) {
		if column+runeWidth(r) > e.width {
			flush(color)
			rows, column = append(rows, ""), 0
		}
		part += string(r)
		column += runeWidth(r)
	}
	for _, r := range e.prompt.Text {
		put(r, e.prompt.Color)
	}
	flush(e.prompt.Color)
	cursorRow, cursorColumn := 0, 0
	for i, r := range append(slices.Clone(e.text), ' ') { // the space is room for the cursor
		r = visible(r)
		if column+runeWidth(r) > e.width {
			flush(e.prompt.TypeColor)
			rows, column = append(rows, ""), 0
		}
		if i == e.cursor {
			cursorRow, cursorColumn = len(rows)-1, column
		}
		if i < len(e.text) {
			put(r, e.prompt.TypeColor)
		}
	}
	flush(e.prompt.TypeColor)
	if hint := e.hint(); column+len(hint) < e.width {
		rows[len(rows)-1] += e.screen.style(dim, hint)
	}
	if room := max(1, e.height-1); len(rows) > room { // show only the part around the cursor
		first := max(0, min(cursorRow-room/2, len(rows)-room))
		rows, cursorRow = rows[first:first+room], cursorRow-first
	}
	rows = append(rows, e.list(e.height-len(rows)-1)...)

	var out strings.Builder
	if e.row > 0 {
		fmt.Fprintf(&out, "\x1b[%dA", e.row) // up
	}
	out.WriteString("\r\x1b[J") // to the start of the row, and clear everything below
	out.WriteString(strings.Join(rows, "\r\n"))
	if down := len(rows) - 1 - cursorRow; down > 0 {
		fmt.Fprintf(&out, "\x1b[%dA", down)
	}
	out.WriteString("\r")
	if cursorColumn > 0 {
		fmt.Fprintf(&out, "\x1b[%dC", cursorColumn) // right
	}
	e.row = cursorRow
	fmt.Fprint(e.screen.w, out.String())
}

// hint shows which argument a command takes, until you type it.
func (e *Editor) hint() string {
	for _, c := range e.prompt.Commands {
		if string(e.text) == c.Name+" " {
			return c.Args
		}
	}
	return ""
}

// list returns the lines of the command list, at most so many.
func (e *Editor) list(room int) []string {
	matches, open := e.matches()
	if !open || room < 2 {
		return nil
	}
	if len(matches) == 0 {
		return []string{e.screen.style(dim, cutLine(fmt.Sprintf("  No command matches %q", string(e.text)), e.width-2))}
	}
	size := min(len(matches), room-1, 12)
	first := max(0, e.selected-size+1)
	names := nameWidth(matches)
	var lines []string
	for i := first; i < first+size; i++ {
		c := matches[i]
		mark, code := "  ", dim
		if i == e.selected {
			mark, code = "❯ ", you
		}
		line := fmt.Sprintf("  %s%-*s  %s", mark, names, c.Name+" "+c.Args, oneLine(printable(c.About), e.width))
		lines = append(lines, e.screen.style(code, cutWidth(line, e.width-1)))
	}
	if more := len(matches) - first - size; more > 0 {
		lines = append(lines, e.screen.style(dim, fmt.Sprintf("    ↓ %d more", more)))
	}
	return lines
}

// finish leaves the line on the screen without the list, and goes below it.
func (e *Editor) finish() {
	if e.prompt.Erase {
		if e.row > 0 {
			fmt.Fprintf(e.screen.w, "\x1b[%dA", e.row)
		}
		fmt.Fprint(e.screen.w, "\r\x1b[J")
		return
	}
	e.closed, e.cursor = true, len(e.text)
	e.height = len(e.text) + 100 // all of it, also if it is longer than the window
	e.prompt.Commands = nil      // no hint either
	e.draw()
	fmt.Fprint(e.screen.w, "\r\n")
}

// Key is a special key with a name, or text.
type Key struct{ Name, Text string }

var keyNames = map[string]string{
	"\r": "enter", "\n": "enter", "\t": "tab", "\x7f": "backspace", "\b": "backspace",
	"\x01": "home", "\x05": "end", "\x02": "left", "\x06": "right", "\x10": "up", "\x0e": "down",
	"\x04": "ctrl-d", "\x15": "ctrl-u", "\x0b": "ctrl-k", "\x17": "ctrl-w",
	"\x1b[A": "up", "\x1b[B": "down", "\x1b[C": "right", "\x1b[D": "left", "\x1b[H": "home", "\x1b[F": "end",
	"\x1bOA": "up", "\x1bOB": "down", "\x1bOC": "right", "\x1bOD": "left", "\x1bOH": "home", "\x1bOF": "end",
	"\x1b[1~": "home", "\x1b[4~": "end", "\x1b[3~": "delete",
	"\x1bb": "word-left", "\x1bf": "word-right", "\x1b\x7f": "ctrl-w",
	"\x1b[1;3D": "word-left", "\x1b[1;3C": "word-right", "\x1b[1;5D": "word-left", "\x1b[1;5C": "word-right",
}

const pasteStart, pasteEnd = "\x1b[200~", "\x1b[201~"

// nextKey takes the first key from the bytes and returns its size. Size 0 means
// that a part is missing. Special keys arrive as several bytes that start with Esc.
func nextKey(data []byte) (Key, int) {
	if len(data) == 0 {
		return Key{}, 0
	}
	if bytes.HasPrefix(data, []byte(pasteStart)) {
		end := bytes.Index(data, []byte(pasteEnd))
		if end < 0 {
			return Key{}, 0
		}
		text := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(data[len(pasteStart):end]))
		return Key{Text: printable(strings.TrimRight(text, "\n"))}, end + len(pasteEnd)
	}
	size := 1
	switch {
	case data[0] == 0x1b && len(data) == 1:
		return Key{Name: "escape"}, 1
	case data[0] == 0x1b && (data[1] == '[' || data[1] == 'O'):
		end := bytes.IndexFunc(data[2:], func(r rune) bool { return r >= '@' && r <= '~' })
		if end < 0 {
			return Key{}, 0
		}
		size = end + 3
	case data[0] == 0x1b:
		size = 2
	case data[0] >= ' ' && data[0] != 0x7f:
		if !utf8.FullRune(data) {
			return Key{}, 0
		}
		r, size := utf8.DecodeRune(data)
		return Key{Text: string(r)}, size
	}
	if name, ok := keyNames[string(data[:size])]; ok {
		return Key{Name: name}, size
	}
	return Key{Name: "unknown"}, size
}

// visible shows the characters that would break the drawing as something else.
func visible(r rune) rune {
	switch {
	case r == '\n':
		return '↵'
	case unicode.IsControl(r):
		return ' '
	}
	return r
}

// runeWidth is how many columns a character takes: Chinese and emoji take two.
func runeWidth(r rune) int {
	switch {
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case r >= 0x1100 && r <= 0x115f, r >= 0x2e80 && r <= 0xa4cf, r >= 0xac00 && r <= 0xd7a3,
		r >= 0xf900 && r <= 0xfaff, r >= 0xfe30 && r <= 0xfe6f, r >= 0xff00 && r <= 0xff60,
		r >= 0x1f300 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

// cutWidth is like cutLine, but counts columns: a line that is too long would wrap.
func cutWidth(line string, width int) string {
	used := 0
	for i, r := range line {
		if used += runeWidth(r); used > width {
			return line[:i]
		}
	}
	return line
}

// stty changes the terminal, or tells us about it. It is a normal Unix program.
func stty(args ...string) (string, error) {
	cmd := exec.Command("stty", args...)
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func terminalSize() (height, width int) {
	out, err := stty("size")
	if err == nil {
		_, err = fmt.Sscan(out, &height, &width)
	}
	if err != nil || height < 1 || width < 10 {
		return 24, 80
	}
	return height, width
}

func isCharDevice(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func readKeys() <-chan []byte {
	keys := make(chan []byte, 16)
	go func() {
		defer close(keys)
		for {
			buffer := make([]byte, 4096)
			n, err := os.Stdin.Read(buffer)
			if n > 0 {
				keys <- buffer[:n]
			}
			if err != nil || n == 0 {
				return
			}
		}
	}()
	return keys
}

func readLines() <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	return lines
}
