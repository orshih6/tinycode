package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
)

const (
	previewLines = 3
	previewWidth = 100

	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	you    = "\x1b[1;36m" // what the user types: bold light blue
)

// Screen decides how things look. Nothing here changes what the model sees.
//
//	what you type   light blue
//	the answer      normal
//	tool calls      a green dot and a bold name (red if it failed)
//	results, notes  grey
type Screen struct {
	mu       *sync.Mutex // sub-agents can print at the same time; shared by all their screens
	w        io.Writer
	color    bool
	indent   string // for the lines of a sub-agent
	quiet    bool   // a sub-agent's text goes to the main agent, not to the user
	parallel bool   // others print too, so "thinking…" could not be removed again
	waiting  bool
	writing  bool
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

// block prints text with the first line after head and the others below it.
func (s *Screen) block(head, code, text string) {
	s.stopWaiting()
	for _, line := range strings.Split(printable(text), "\n") {
		fmt.Fprintln(s.w, s.style(dim, s.indent)+head+s.style(lineColor(code, line), line))
		head = strings.Repeat(" ", 4)
	}
}

// lineColor makes removed lines red and added lines green.
func lineColor(code, line string) string {
	switch {
	case code != "diff":
		return code
	case strings.HasPrefix(line, "- "):
		return red
	default:
		return green
	}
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
	}
	fmt.Fprint(s.w, printable(piece))
}

// EndText finishes the line after the last piece.
func (s *Screen) EndText() {
	defer s.lock()()
	s.stopWaiting()
	if s.writing {
		s.writing = false
		fmt.Fprintln(s.w)
	}
}

// Tool prints a call. If the user must decide, it shows everything: nobody
// should say yes to something they cannot see. Nothing else is printed until ask
// has the answer, so the question always belongs to the call above it.
func (s *Screen) Tool(t Tool, args Args, ask func() bool) bool {
	defer s.lock()()
	all := ask != nil
	s.stopWaiting()
	title := printable(t.Title(args))
	short := oneLine(title, previewWidth)
	fmt.Fprintln(s.w)
	fmt.Fprintln(s.w, s.style(dim, s.indent)+s.style(green, "●")+" "+s.style(bold, t.Name)+" "+short)
	switch {
	case t.Detail != nil && all:
		s.block("    ", "diff", t.detail(args))
	case t.Detail != nil:
		s.block("    ", "diff", collapse(t.detail(args), ""))
	case all && short != title:
		s.block("    ", "", title)
	}
	return ask == nil || ask()
}

// Result prints a short view of what a tool returned. /expand shows all of it.
func (s *Screen) Result(run ToolRun, summary string, number int, failed bool) {
	defer s.lock()()
	code, text := dim, summary
	if failed {
		code = red
	}
	if text == "" {
		note := ""
		if !s.quiet {
			note = fmt.Sprintf("/expand %d", number)
		}
		if text = strings.Trim(run.Output, "\n"); text == "" {
			text = "(no output)"
		}
		text = collapse(text, note)
	}
	s.block("  "+s.style(dim, "⎿")+" ", code, text)
}

// Note prints a line from tinycode itself.
func (s *Screen) Note(text string) { defer s.lock()(); s.block("  ", dim, text) }

// Print prints normal text.
func (s *Screen) Print(text string) { defer s.lock()(); s.block("", "", text) }

// Error prints a problem.
func (s *Screen) Error(err error) { defer s.lock()(); s.block("", red, "error: "+err.Error()) }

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
