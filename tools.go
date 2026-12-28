package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	bashTimeout = 2 * time.Minute
	maxOutput   = 30_000 // bytes of tool output the model gets to see
	readLimit   = 500    // lines that read returns if the model does not say how many
)

// Args holds the arguments of a tool call, all as text.
type Args map[string]string

// Param is one argument of a tool.
type Param struct {
	Name, Description string
	Optional, Number  bool
}

// Tool is something the model can ask the harness to do. The model sees only the
// name, the description and the parameters.
type Tool struct {
	Name          string
	Description   string
	Params        []Param
	NeedsApproval func(Args) bool
	Run           func(context.Context, Args) (string, error)
	Schema        json.RawMessage // for MCP tools: used in place of Params

	// For the screen only:
	Title   func(Args) string                  // one short line
	Detail  func(Args) string                  // everything the user should see before saying yes; Title if nil
	Summary func(args Args, out string) string // shown in place of the output, if set
}

func (t Tool) detail(args Args) string {
	if t.Detail != nil {
		return printable(t.Detail(args))
	}
	return printable(t.Title(args))
}

func always(Args) bool { return true }
func never(Args) bool  { return false }

func outside(args Args) bool { return !insideWorkdir(args["path"]) }

func findTool(tools []Tool, name string) (Tool, bool) {
	for _, t := range tools {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// readTools cannot change anything, so they do not ask. Sub-agents get only these.
func readTools() []Tool {
	return []Tool{
		{
			Name:        "read",
			Description: "Read a text file. Returns the first 500 lines; for a longer file, use start and lines to read only the part you need.",
			Params: []Param{
				{Name: "path", Description: "Path of the file"},
				{Name: "start", Description: "First line to read, counted from 1", Optional: true, Number: true},
				{Name: "lines", Description: "How many lines to read", Optional: true, Number: true},
			},
			NeedsApproval: outside,
			Run: func(_ context.Context, args Args) (string, error) {
				return readFile(args["path"], args["start"], args["lines"])
			},
			Title: func(args Args) string {
				title := shortPath(args["path"])
				if args["start"] != "" {
					title += " from line " + args["start"]
				}
				return title
			},
			Summary: func(_ Args, out string) string { return "Read " + plural(countLines(out), "line") },
		},
		{
			Name:        "search",
			Description: "Find text in files. Returns path:line: text for each match, at most 100. Prefer this to grep in bash. Skips .git, node_modules, binary files and very large files.",
			Params: []Param{
				{Name: "pattern", Description: "A regular expression (Go syntax); (?i) at the start ignores case"},
				{Name: "path", Description: "File or folder to search; the working directory if left out", Optional: true},
			},
			NeedsApproval: func(args Args) bool { return args["path"] != "" && outside(args) },
			Run: func(ctx context.Context, args Args) (string, error) {
				return search(ctx, args["pattern"], args["path"])
			},
			Title: func(args Args) string {
				if args["path"] == "" {
					return args["pattern"]
				}
				return args["pattern"] + " in " + shortPath(args["path"])
			},
			Summary: func(_ Args, out string) string {
				if out == noMatches {
					return "No matches"
				}
				return "Found " + plural(countLines(out), "line")
			},
		},
	}
}

// allTools is the full list for the main agent. To add a tool, add an entry here.
func allTools(a *Agent) []Tool {
	tools := append(readTools(),
		Tool{
			Name:        "bash",
			Description: "Run a shell command in the working directory and return stdout and stderr together. Each call is a new shell that starts in the working directory, so do not cd there, and variables do not carry over. Stops after 2 minutes. Use it to list files, run tests and use git.",
			Params: []Param{
				{Name: "command", Description: "The command to run"},
				{Name: "background", Description: "true for a command that does not end, for example a web server. You get a number for the job tool. It is stopped when this program ends", Optional: true},
			},
			NeedsApproval: always,
			Run: func(ctx context.Context, args Args) (string, error) {
				if args["background"] == "true" {
					argv, err := a.settings.Sandbox.wrap("bash", "-c", args["command"])
					if err != nil {
						return "", err
					}
					return a.jobs.start(args["command"], argv)
				}
				return a.runBash(ctx, args["command"])
			},
			Title: func(args Args) string {
				if args["background"] == "true" {
					return args["command"] + " (in the background)"
				}
				return args["command"]
			},
		},
		Tool{
			Name:        "write",
			Description: "Create a file, or replace the whole content of an existing one. Use edit for a small change.",
			Params: []Param{
				{Name: "path", Description: "Path of the file"},
				{Name: "content", Description: "The full new content"},
			},
			NeedsApproval: always,
			Run: func(_ context.Context, args Args) (string, error) {
				return "ok", a.change(args["path"], func() error {
					if err := os.MkdirAll(filepath.Dir(args["path"]), 0o755); err != nil {
						return err
					}
					return os.WriteFile(args["path"], []byte(args["content"]), 0o644)
				})
			},
			Title:   func(args Args) string { return shortPath(args["path"]) },
			Detail:  func(args Args) string { return prefixLines("+ ", args["content"]) },
			Summary: func(args Args, _ string) string { return "Wrote " + plural(countLines(args["content"]), "line") },
		},
		Tool{
			Name:        "edit",
			Description: "Replace one piece of text in a file. old must match the file exactly and appear exactly once, so include enough surrounding lines.",
			Params: []Param{
				{Name: "path", Description: "Path of the file"},
				{Name: "old", Description: "The exact text to replace"},
				{Name: "new", Description: "The text to put in its place"},
			},
			NeedsApproval: always,
			Run: func(_ context.Context, args Args) (string, error) {
				return "ok", a.change(args["path"], func() error { return editFile(args["path"], args["old"], args["new"]) })
			},
			Title:  func(args Args) string { return shortPath(args["path"]) },
			Detail: func(args Args) string { return prefixLines("- ", args["old"]) + "\n" + prefixLines("+ ", args["new"]) },
			Summary: func(args Args, _ string) string {
				return fmt.Sprintf("Replaced %s with %s", plural(countLines(args["old"]), "line"), plural(countLines(args["new"]), "line"))
			},
		},
		Tool{
			Name:          "remember",
			Description:   "Save one short fact for future chats in this project. Use it only when the user says to remember something, not for things they just mention. Never save passwords or keys.",
			Params:        []Param{{Name: "fact", Description: "The fact, in one sentence"}},
			NeedsApproval: always,
			Run:           func(_ context.Context, args Args) (string, error) { return "ok", remember(args["fact"]) },
			Title:         func(args Args) string { return args["fact"] },
			Summary:       func(Args, string) string { return "Saved in " + memoryFile },
		},
		Tool{
			Name:          "todo",
			Description:   "Write down your plan for a task with three or more steps, and update it as you go. Send the whole list every time.",
			Params:        []Param{{Name: "list", Description: "One step per line: '[ ] step' to do, '[>] step' doing now, '[x] step' done"}},
			NeedsApproval: never,
			Run: func(_ context.Context, args Args) (string, error) {
				a.todo = strings.TrimSpace(args["list"])
				return "ok", nil
			},
			Title: func(Args) string { return "" },
			Summary: func(args Args, _ string) string {
				return strings.NewReplacer("[ ]", "☐", "[>]", "▶", "[x]", "✔").Replace(args["list"])
			},
		},
		jobTool(a),
		fetchTool(),
		lookTool(a),
		agentTool(a),
	)
	if len(a.skills) > 0 {
		tools = append(tools, skillTool(a.skills))
	}
	return tools
}

// readFile returns part of a file. If there is more, it says so at the end.
func readFile(path, start, count string) (string, error) {
	if isImage(path) {
		return "", errors.New("this is an image; use the look tool")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	from, limit := 1, readLimit
	if start != "" {
		if from, err = strconv.Atoi(start); err != nil || from < 1 {
			return "", fmt.Errorf("start must be a number from 1")
		}
	}
	if count != "" {
		if limit, err = strconv.Atoi(count); err != nil || limit < 1 {
			return "", fmt.Errorf("lines must be a number from 1")
		}
	}
	if len(lines) == 0 {
		return "", nil
	}
	if from > len(lines) {
		return "", fmt.Errorf("the file has only %d lines", len(lines))
	}
	to := len(lines)
	if limit < to-from+1 {
		to = from + limit - 1
	}
	text := strings.Join(lines[from-1:to], "")
	if from > 1 || to < len(lines) {
		text = strings.TrimSuffix(text, "\n") + fmt.Sprintf("\n[lines %d-%d of %d]", from, to, len(lines))
	}
	return text, nil
}

func (a *Agent) runBash(ctx context.Context, command string) (string, error) {
	argv, err := a.settings.Sandbox.wrap("bash", "-c", command)
	if err != nil {
		return "", err
	}
	return runProgram(ctx, argv, nil, "")
}

// runProgram runs a command to its end and returns stdout and stderr together.
func runProgram(ctx context.Context, argv, env []string, input string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, bashTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	// Own process group, so that stopping the command also stops its children.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("stopped after %s", bashTimeout)
	}
	return string(out), err
}

func editFile(path, old, new string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if old == "" {
		return fmt.Errorf("old must not be empty")
	}
	if n := strings.Count(string(data), old); n != 1 {
		return fmt.Errorf("old must appear exactly once in %s, found %d", path, n)
	}
	return os.WriteFile(path, []byte(strings.Replace(string(data), old, new, 1)), info.Mode().Perm())
}

// parse reads the arguments and checks them. Models do send broken JSON sometimes.
func (t Tool) parse(arguments string) (Args, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &values); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	if t.Schema != nil {
		return Args{"json": arguments}, nil // the MCP server checks them
	}
	args := Args{}
	for _, p := range t.Params {
		raw, ok := values[p.Name]
		if !ok || string(raw) == "null" {
			if !p.Optional {
				return nil, fmt.Errorf("invalid arguments: %q is missing", p.Name)
			}
			continue
		}
		var text string
		if json.Unmarshal(raw, &text) != nil {
			text = string(raw) // a number, for example 12
		}
		args[p.Name] = text
	}
	return args, nil
}

// insideWorkdir reports whether path, with symlinks followed, is in the working directory.
func insideWorkdir(path string) bool {
	wd, err := os.Getwd()
	if err != nil {
		return false
	}
	return inside(path, wd)
}

// inside reports whether path is in the folder. Symlinks are followed, because a
// link in the project can point out of it. The end of the path need not exist yet.
func inside(path, folder string) bool {
	path, err := realPath(path)
	if err != nil {
		return false
	}
	if folder, err = realPath(folder); err != nil {
		return false
	}
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

func realPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		path = wd + "/" + path // not Join: it would remove "link/..", which can lead out of the project
	}
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		return real, nil
	}
	// Something is missing. A link to nothing, or "..", could lead anywhere, so refuse those.
	if _, linkErr := os.Lstat(path); linkErr == nil || !errors.Is(err, fs.ErrNotExist) || strings.Contains(path, "..") {
		return "", err
	}
	parent, err := realPath(filepath.Dir(path))
	return filepath.Join(parent, filepath.Base(path)), err
}

// truncate keeps the start and the end of a long output.
func truncate(s string) string {
	if len(s) <= maxOutput {
		return s
	}
	half := maxOutput / 2
	return strings.ToValidUTF8(s[:half], "") +
		fmt.Sprintf("\n\n[... %d bytes left out ...]\n\n", len(s)-maxOutput) +
		strings.ToValidUTF8(s[len(s)-half:], "")
}
