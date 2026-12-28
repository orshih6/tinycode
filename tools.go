package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const (
	bashTimeout = 2 * time.Minute
	maxOutput   = 30_000 // bytes of tool output the model gets to see
)

// Args holds the arguments of a tool call. All arguments are strings.
type Args map[string]string

// Param is one argument of a tool. All of them are required.
type Param struct{ Name, Description string }

// Tool is something the model can ask the harness to do.
type Tool struct {
	Name          string
	Description   string
	Params        []Param
	NeedsApproval func(Args) bool
	Describe      func(Args) string // what the user sees
	Run           func(context.Context, Args) (string, error)
}

func always(Args) bool { return true }

// defaultTools is the full tool list. To add a tool, add an entry here.
func defaultTools() []Tool {
	return []Tool{
		{
			Name:          "bash",
			Description:   "Run a shell command in the working directory and return stdout and stderr together. Each call is a new shell, so cd and variables do not carry over. Stops after 2 minutes. Use it to list and search files, run tests and use git.",
			Params:        []Param{{"command", "The command to run"}},
			NeedsApproval: always,
			Describe:      func(args Args) string { return args["command"] },
			Run:           func(ctx context.Context, args Args) (string, error) { return runBash(ctx, args["command"]) },
		},
		{
			Name:          "read",
			Description:   "Read a whole text file. For a very long file, use bash with sed to read a part of it.",
			Params:        []Param{{"path", "Path of the file"}},
			NeedsApproval: func(args Args) bool { return !insideWorkdir(args["path"]) },
			Describe:      func(args Args) string { return args["path"] },
			Run: func(_ context.Context, args Args) (string, error) {
				data, err := os.ReadFile(args["path"])
				return string(data), err
			},
		},
		{
			Name:          "write",
			Description:   "Create a file, or replace the whole content of an existing one. Use edit for a small change.",
			Params:        []Param{{"path", "Path of the file"}, {"content", "The full new content"}},
			NeedsApproval: always,
			Describe:      func(args Args) string { return args["path"] + "\n" + args["content"] },
			Run: func(_ context.Context, args Args) (string, error) {
				if err := os.MkdirAll(filepath.Dir(args["path"]), 0o755); err != nil {
					return "", err
				}
				return "ok", os.WriteFile(args["path"], []byte(args["content"]), 0o644)
			},
		},
		{
			Name:        "edit",
			Description: "Replace one piece of text in a file. old must match the file exactly and appear exactly once, so include enough surrounding lines.",
			Params: []Param{
				{"path", "Path of the file"}, {"old", "The exact text to replace"}, {"new", "The text to put in its place"},
			},
			NeedsApproval: always,
			Describe: func(args Args) string {
				return args["path"] + "\n" + prefixLines("- ", args["old"]) + "\n" + prefixLines("+ ", args["new"])
			},
			Run: func(_ context.Context, args Args) (string, error) {
				return "ok", editFile(args["path"], args["old"], args["new"])
			},
		},
		{
			Name:          "remember",
			Description:   "Save one short fact for future chats in this project. Use it only when the user says to remember something, not for things they just mention. Never save passwords or keys.",
			Params:        []Param{{"fact", "The fact, in one sentence"}},
			NeedsApproval: always,
			Describe:      func(args Args) string { return args["fact"] },
			Run:           func(_ context.Context, args Args) (string, error) { return "ok", remember(args["fact"]) },
		},
	}
}

func runBash(ctx context.Context, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, bashTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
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
	var args Args
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	for _, p := range t.Params {
		if _, ok := args[p.Name]; !ok {
			return nil, fmt.Errorf("invalid arguments: %q is missing", p.Name)
		}
	}
	return args, nil
}

// insideWorkdir reports whether path, with symlinks followed, is in the working directory.
func insideWorkdir(path string) bool {
	wd, err := os.Getwd()
	if err != nil {
		return false
	}
	if wd, err = filepath.EvalSymlinks(wd); err != nil {
		return false
	}
	if path, err = filepath.Abs(path); err != nil {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(wd, real)
	return err == nil && filepath.IsLocal(rel)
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

// printable removes control characters, so that model output cannot use
// terminal escape codes to hide part of a command from the user.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return '�'
		}
		return r
	}, s)
}

func prefixLines(prefix, s string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}
