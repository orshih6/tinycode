package main

import (
	"fmt"
	"strings"
)

const (
	previewLines = 3
	previewWidth = 100
)

// ToolRun is a finished tool call, kept so that /expand can show it in full.
// It is only for the screen; the model never sees it.
type ToolRun struct {
	Name, Detail, Output string
}

// result is the short view that is printed after a tool has run.
func (r ToolRun) result(number int) string {
	output := strings.Trim(r.Output, "\n")
	if output == "" {
		output = "(no output)"
	}
	return "  ⎿ " + strings.ReplaceAll(collapse(output, fmt.Sprintf("call %d", number)), "\n", "\n    ")
}

// full is the long view that /expand prints.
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
		if runes := []rune(line); len(runes) > previewWidth {
			lines[i] = string(runes[:previewWidth]) + "…"
		}
	}
	if hidden > 0 {
		more := fmt.Sprintf("… +%d lines", hidden)
		if note != "" {
			more += " · " + note
		}
		lines = append(lines, more)
	}
	return strings.Join(lines, "\n")
}
