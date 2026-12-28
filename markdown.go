package main

import (
	"fmt"
	"io"
	"regexp"
	"strings"
)

const (
	cyan     = "\x1b[36m"
	maxWidth = 100 // longer lines are hard to read
)

// Markdown draws the model's answer. Models write **bold**, `code` and lists, and
// the raw signs are hard to read. The text arrives in small pieces, so we draw
// word by word: a word is the smallest part that we can move to the next line.
//
// It knows only the common signs. Everything else is shown as it is.
type Markdown struct {
	w      io.Writer
	width  int
	column int
	indent int    // for the next rows of a list item
	word   string // not finished yet
	inLine bool   // the first word of the line is already there
	fence  bool   // between ``` and ```
	diff   bool   // the code there is a diff
	head   bool
	bold   bool
	code   bool
}

var listNumber = regexp.MustCompile(`^\d+[.)]$`)

func (m *Markdown) Write(text string) {
	for _, r := range text {
		switch {
		case r == '\n':
			m.endLine()
		case r == ' ' && !m.fence && !strings.HasPrefix(m.word, "```"):
			m.endWord()
			afterSign := m.head && m.column == 0 // no space where the # was
			if m.column < m.width && !afterSign {
				fmt.Fprint(m.w, " ")
				m.column++
			}
		default:
			m.word += string(r)
		}
	}
}

func (m *Markdown) endLine() {
	switch {
	case strings.HasPrefix(strings.TrimSpace(m.word), "```"): // the signs themselves are not shown
		m.diff = strings.HasSuffix(m.word, "diff")
		m.fence, m.word = !m.fence, ""
		if m.inLine { // text before the signs
			fmt.Fprintln(m.w)
		} else if m.column > 0 { // only spaces
			fmt.Fprint(m.w, "\r\x1b[K")
		}
	case m.fence:
		m.diff = m.diff || strings.HasPrefix(m.word, "diff --git ")
		color := cyan
		if m.diff {
			color = diffColor(m.word)
		}
		fmt.Fprintln(m.w, "  "+paint(color, strings.ReplaceAll(m.word, "\t", "    ")))
	default:
		m.endWord()
		fmt.Fprintln(m.w)
	}
	*m = Markdown{w: m.w, width: m.width, fence: m.fence, diff: m.diff}
}

// Close draws what is left when the answer ends.
func (m *Markdown) Close() {
	if m.word != "" || m.column > 0 {
		m.endLine()
	}
}

func (m *Markdown) endWord() {
	word := m.word
	if m.word = ""; word == "" {
		return
	}
	if !m.inLine {
		m.inLine = true
		switch {
		case strings.Trim(word, "#") == "":
			m.head = true
			return
		case word == "-" || word == "*":
			m.indent = m.column + 2
			m.put("•", dim)
			return
		case listNumber.MatchString(word):
			m.indent = m.column + len(word) + 1
		case word == ">":
			m.indent = m.column
			m.put("│", dim)
			return
		}
	}

	// First find the styles, then we know how wide the word really is.
	type part struct{ text, color string }
	var parts []part
	width, start := 0, true
	for word != "" {
		size := strings.IndexAny(word, "`*")
		switch {
		case word[0] == '`':
			m.code, word = !m.code, word[1:]
			start = false
			continue
		case !m.code && strings.HasPrefix(word, "**") && (m.bold || start && len(word) > 2):
			m.bold, word = !m.bold, word[2:]
			continue
		case size == 0:
			size = 1
		case size < 0:
			size = len(word)
		}
		color := ""
		if m.bold || m.head {
			color = bold
		}
		if m.code {
			color += cyan
		}
		text := word[:size]
		parts = append(parts, part{text, color})
		for _, r := range text {
			width += runeWidth(r)
		}
		start = strings.Trim(text, `("'[`) == ""
		word = word[size:]
	}
	if m.column+width > m.width && m.column > m.indent {
		fmt.Fprint(m.w, "\n"+strings.Repeat(" ", m.indent))
		m.column = m.indent
	}
	for _, p := range parts {
		m.put(p.text, p.color)
	}
}

func (m *Markdown) put(text, color string) {
	fmt.Fprint(m.w, paint(color, text))
	for _, r := range text {
		m.column += runeWidth(r)
	}
}

func paint(color, text string) string {
	if color == "" || text == "" {
		return text
	}
	return color + text + reset
}

func diffColor(line string) string {
	switch {
	case strings.HasPrefix(line, "+"):
		return green
	case strings.HasPrefix(line, "-"):
		return red
	}
	return dim
}
