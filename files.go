package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// When you type @main.go, the content of the file goes into the message list
// together with your request. The model does not need a step to read it.

const maxFiles = 20_000

// projectFiles returns the names for the list after "@". Git knows best which
// files belong to the project; without git we look ourselves. fsmonitor is a program
// that a project's git settings can name, and git would run it here.
func projectFiles() []string {
	var files []string
	if out, err := exec.Command("git", "-c", "core.fsmonitor=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output(); err == nil {
		files = strings.Split(strings.Trim(string(out), "\x00"), "\x00")
	} else {
		_ = filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
			hidden := strings.HasPrefix(entry.Name(), ".") && path != "."
			switch {
			case err != nil:
				return nil
			case entry.IsDir() && (hidden || entry.Name() == "node_modules"):
				return filepath.SkipDir
			case len(files) == maxFiles:
				return filepath.SkipAll
			case !entry.IsDir() && !hidden:
				files = append(files, path)
			}
			return nil
		})
	}
	var usable []string
	for _, file := range files {
		if file != "" && !strings.ContainsAny(file, " \n\t") { // a space ends the name
			usable = append(usable, file)
		}
	}
	return usable
}

// attach adds the files that the prompt names with @ as a message before it.
func (a *Agent) attach(ctx context.Context, prompt string) error {
	a.images = nil // an earlier try may have failed halfway
	var text strings.Builder
	var names []string
	seen := map[string]bool{}
	for _, word := range strings.Fields(prompt) {
		path, ok := strings.CutPrefix(word, "@")
		if !ok {
			continue
		}
		if !isFile(path) {
			path = strings.TrimRight(path, ".,;:!?)")
		}
		// Only the project: a text that you paste could name any file.
		if seen[path] || !isFile(path) || !insideWorkdir(path) || a.settings.denies("read", path) {
			continue
		}
		seen[path] = true
		if isImage(path) {
			if err := a.addImage(ctx, path); err != nil {
				return err
			}
			names = append(names, path)
			continue
		}
		content, err := a.readFile(path, "", "")
		if err != nil {
			return err
		}
		if bytes.IndexByte([]byte(content), 0) >= 0 {
			return fmt.Errorf("%s is not a text file", path)
		}
		fmt.Fprintf(&text, "Content of %s:\n\n%s\n\n", path, truncate(content))
		names = append(names, path)
	}
	if len(names) == 0 {
		return nil
	}
	a.addWithImages(strings.TrimSpace("I attach " + strings.Join(names, ", ") + " for my next request.\n\n" + text.String()))
	a.screen.Note("attached " + strings.Join(names, ", "))
	return nil
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
