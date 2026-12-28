package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	maxMatches    = 100
	maxSearchFile = 1 << 20
	noMatches     = "no matches"
)

// search is a small grep. It returns only the lines that match, so the model can
// find a place in the code without reading whole files into its context.
func (a *Agent) search(ctx context.Context, pattern, root string) (string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", err
	}
	if root == "" {
		root = "."
	}
	var out strings.Builder
	matches := 0
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if path == root {
				return err
			}
			return nil // a folder we may not read; go on with the others
		}
		if entry.IsDir() {
			if name := entry.Name(); path != root && (name == ".git" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		// Links are skipped too: they can point outside the project.
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxSearchFile {
			return nil
		}
		data, err := a.settings.Sandbox.readForSearch(path)
		if err != nil || bytes.IndexByte(data, 0) >= 0 { // a zero byte means a binary file
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			if !re.MatchString(line) {
				continue
			}
			if matches == maxMatches {
				fmt.Fprintf(&out, "[stopped at %d matches; use a more exact pattern]\n", maxMatches)
				return filepath.SkipAll
			}
			matches++
			fmt.Fprintf(&out, "%s:%d: %s\n", path, i+1, oneLine(line, 200))
		}
		return nil
	})
	if err == nil && matches == 0 {
		return noMatches, nil
	}
	return out.String(), err
}
