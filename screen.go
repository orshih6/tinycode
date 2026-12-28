package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	previewLines = 3
	previewWidth = 100
	margin       = "     " // for everything below a tool call

	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	you    = "\x1b[1;36m" // what the user types: bold light blue
)

var colors = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// Screen decides how things look. Nothing here changes what the model sees.
//
//	what you type   light blue
//	the answer      normal
//	tool calls      a green dot and a bold name
//	results, notes  grey
//	problems        red
type Screen struct {
	mu       *sync.Mutex // sub-agents can print at the same time; shared by all their screens
	w        io.Writer
	color    bool
	indent   string // for the lines of a sub-agent
	quiet    bool   // a sub-agent's text goes to the main agent, not to the user
	parallel bool   // others print too, so "thinking…" could not be removed again
	waiting  bool
	writing  bool
	markdown *Markdown // draws the answer; nil if there are no colors
}

func newScreen(w io.Writer, color bool) *Screen {
	return &Screen{mu: &sync.Mutex{}, w: w, color: color}
}

// lock is used as "defer s.lock()()": lock now, unlock at the end.
func (s *Screen) lock() func() {
	s.mu.Lock()
	return s.mu.Unlock
}

func (s *Screen) style(code, text string) string {
	if !s.color || text == "" {
		return text
	}
	return code + text + reset
}

// block prints text with the first row after head, and the others after rest.
// A line that is too long goes on below, in the same column.
func (s *Screen) block(head, rest, code, text string) {
	s.stopWaiting()
	room := s.width() - utf8.RuneCountInString(s.indent)
	for _, line := range strings.Split(printable(text), "\n") {
		color := code
		if code == "diff" {
			color = diffColor(line)
		}
		for _, row := range s.rows(line, head, rest, room) {
			fmt.Fprintln(s.w, s.style(dim, s.indent)+head+s.style(color, row))
			head = rest
		}
	}
}

// rows cuts a line into parts that fit after head, or after rest. It cuts at a
// space if it can, and leaves nothing out.
func (s *Screen) rows(line, head, rest string, room int) []string {
	if !s.color || room < 40 {
		return []string{line}
	}
	line = strings.ReplaceAll(line, "\t", "    ")
	var rows []string
	for {
		row := cutWidth(line, room-utf8.RuneCountInString(colors.ReplaceAllString(head, "")))
		if space := strings.LastIndex(row, " "); len(row) < len(line) && space > len(row)/2 {
			row = row[:space+1]
		}
		rows = append(rows, row)
		if line = line[len(row):]; line == "" {
			return rows
		}
		head = rest
	}
}

func (s *Screen) width() int {
	_, width := terminalSize()
	return width
}

// Text prints a piece of the model's answer while it is being written.
func (s *Screen) Text(piece string) {
	if s.quiet {
		return
	}
	defer s.lock()()
	s.stopWaiting()
	if !s.writing {
		s.writing = true
		fmt.Fprintln(s.w)
		if s.color {
			s.markdown = &Markdown{w: s.w, width: min(s.width(), maxWidth)}
		}
	}
	if s.color {
		s.markdown.Write(printable(piece))
	} else {
		fmt.Fprint(s.w, printable(piece)) // for a file or a script: exactly what the model wrote
	}
}

// EndText finishes the line after the last piece.
func (s *Screen) EndText() {
	defer s.lock()()
	s.stopWaiting()
	if s.writing {
		s.writing = false
		if s.color {
			s.markdown.Close()
		} else {
			fmt.Fprintln(s.w)
		}
	}
}

// Tool prints a call. If the user must decide, it shows everything: nobody
// should say yes to something they cannot see. Nothing else is printed until ask
// has the answer, so the question always belongs to the call above it.
func (s *Screen) Tool(t Tool, args Args, ask func() bool) bool {
	defer s.lock()()
	all := ask != nil
	s.stopWaiting()
	title := withoutCd(t.Title(args))
	if !all {
		title = oneLine(title, min(previewWidth, max(20, s.width()-len(s.indent+t.Name)-6)))
	}
	fmt.Fprintln(s.w)
	s.block(s.style(green, "●")+" "+s.style(bold, t.Name)+" ", margin, "", title)
	if t.Detail != nil {
		detail := t.detail(args)
		if !all {
			detail = collapse(detail, "")
		}
		s.block(margin, margin, "diff", detail)
	}
	return ask == nil || ask()
}

// Result prints a short view of what a tool returned. /expand shows all of it.
func (s *Screen) Result(run ToolRun, summary string, number int, err error) {
	defer s.lock()()
	text, problem := summary, ""
	if err != nil {
		problem = "\nerror: " + err.Error()
	}
	if text == "" {
		note := ""
		if !s.quiet {
			note = fmt.Sprintf("/expand %d", number)
		}
		text = strings.Trim(strings.TrimSuffix(run.Output, problem), "\n")
		if text == "" && problem == "" {
			text = "(no output)"
		}
		text = collapse(text, note)
	}
	head := "  " + s.style(dim, "└") + "  "
	if text != "" {
		s.block(head, margin, dim, text)
		head = margin
	}
	if problem != "" { // never hidden behind a long output
		s.block(head, margin, red, collapse(strings.TrimSpace(problem), ""))
	}
}

// Note prints a line from tinycode itself.
func (s *Screen) Note(text string) { defer s.lock()(); s.block("  ", "  ", dim, text) }

// Print prints normal text.
func (s *Screen) Print(text string) { defer s.lock()(); s.block("", "", "", text) }

// Error prints a problem.
func (s *Screen) Error(err error) { defer s.lock()(); s.block("", "", red, "error: "+err.Error()) }

// API prints the text of a request or a response, for /show.
func (s *Screen) API(text string) {
	defer s.lock()()
	s.stopWaiting()
	title, body, _ := strings.Cut(printable(text), "\n")
	fmt.Fprintf(s.w, "\n%s\n%s\n", s.style(yellow, title), s.style(dim, body))
}

// Wait shows that the model is thinking. The next output replaces it.
func (s *Screen) Wait() {
	defer s.lock()()
	if s.color && !s.parallel {
		s.waiting = true
		fmt.Fprint(s.w, s.style(dim, s.indent+"  thinking…"))
	}
}

func (s *Screen) stopWaiting() {
	if s.waiting {
		s.waiting = false
		fmt.Fprint(s.w, "\r\x1b[K") // go to the start of the line and clear it
	}
}

// Inside is the screen of a sub-agent: a line on the left, and no text.
func (s *Screen) Inside() *Screen {
	return &Screen{mu: s.mu, w: s.w, color: s.color, parallel: s.parallel, indent: s.indent + "  │ ", quiet: true}
}

// Numbered is the screen of one of several calls that run at the same time.
// The number at the start of each line shows which call it belongs to.
func (s *Screen) Numbered(n int) *Screen {
	return &Screen{mu: s.mu, w: s.w, color: s.color, parallel: true, indent: fmt.Sprintf("%s%d ", s.indent, n), quiet: s.quiet}
}

// withoutCd hides "cd PROJECT &&" before a command. Models like to write it, but
// the command starts in that folder anyway.
func withoutCd(command string) string {
	wd, err := os.Getwd()
	if err != nil {
		return command
	}
	return strings.TrimPrefix(command, "cd "+wd+" && ")
}

// ToolRun is a finished tool call, kept so that /expand can show it in full.
type ToolRun struct {
	Name, Detail, Output string
}

func (r ToolRun) full(number int) string {
	return fmt.Sprintf("── call %d: %s ──\n%s\n── result ──\n%s", number, r.Name, r.Detail, strings.Trim(r.Output, "\n"))
}

// collapse keeps the first lines of a text and says how many it left out.
func collapse(text, note string) string {
	lines := strings.Split(text, "\n")
	hidden := len(lines) - previewLines
	if hidden > 0 {
		lines = lines[:previewLines]
	}
	for i, line := range lines {
		lines[i] = cutLine(line, previewWidth)
	}
	if hidden > 0 {
		more := "… +" + plural(hidden, "line")
		if note != "" {
			more += " · " + note
		}
		lines = append(lines, more)
	}
	return strings.Join(lines, "\n")
}

// oneLine returns the first line of a text, cut to width.
func oneLine(text string, width int) string {
	first, _, more := strings.Cut(strings.TrimSpace(text), "\n")
	if first = cutLine(first, width); more && !strings.HasSuffix(first, "…") {
		first += " …"
	}
	return first
}

func cutLine(line string, width int) string {
	if runes := []rune(line); len(runes) > width {
		return string(runes[:width]) + "…"
	}
	return line
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func countLines(text string) int {
	if text == "" {
		return 0
	}
	return strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
}

func prefixLines(prefix, s string) string {
	return prefix + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n"+prefix)
}

// shortPath shows a path in the project without the long part before it.
func shortPath(path string) string {
	wd, err := os.Getwd()
	if err != nil || !filepath.IsAbs(path) {
		return path
	}
	if rel, err := filepath.Rel(wd, path); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return path
}

// printable removes control characters, so that model output cannot use
// terminal escape codes to hide part of a command from the user.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return '\uFFFD'
		}
		return r
	}, s)
}
