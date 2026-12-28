package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Skill is a text file with instructions for one kind of work, for example how to
// make a release. The model always sees the name and the description. It gets the
// rest only when it calls the skill tool, so 50 skills cost almost nothing.
//
//	~/.tinycode/skills/NAME/SKILL.md   yours, for every project
//	.tinycode/skills/NAME/SKILL.md     the project's; it wins over yours
type Skill struct {
	Name, Description, Text string
	Dir                     string // scripts and other files of the skill can be here
}

func loadSkills(folders []string) ([]Skill, error) {
	var skills []Skill
	for _, folder := range folders {
		files, err := filepath.Glob(filepath.Join(folder, "skills", "*", "SKILL.md"))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			head, text, err := readTextFile(file, filepath.Base(filepath.Dir(file)))
			if err != nil {
				return nil, err
			}
			skill := Skill{head["name"], head["description"], text, filepath.Dir(file)}
			skills = slices.DeleteFunc(skills, func(s Skill) bool { return s.Name == skill.Name })
			skills = append(skills, skill)
		}
	}
	return skills, nil
}

// use returns what goes into the message list when the skill is needed.
func (s Skill) use() string {
	return fmt.Sprintf("Instructions of the skill %q. Its files are in %s.\n\n%s", s.Name, s.Dir, s.Text)
}

func findSkill(skills []Skill, name string) (Skill, bool) {
	i := slices.IndexFunc(skills, func(s Skill) bool { return s.Name == name })
	if i < 0 {
		return Skill{}, false
	}
	return skills[i], true
}

func skillTool(skills []Skill) Tool {
	description := "Load the instructions of a skill. If a task fits one of these skills, load it before you start:"
	for _, s := range skills {
		description += "\n- " + s.Name + ": " + s.Description
	}
	return Tool{
		Name:          "skill",
		Description:   description,
		Params:        []Param{{Name: "name", Description: "Name of the skill"}},
		NeedsApproval: never,
		Run: func(_ context.Context, args Args) (string, error) {
			skill, ok := findSkill(skills, args["name"])
			if !ok {
				return "", fmt.Errorf("there is no skill named %q", args["name"])
			}
			return skill.use(), nil
		},
		Title:   func(args Args) string { return args["name"] },
		Summary: func(_ Args, out string) string { return "Loaded " + plural(countLines(out), "line") },
	}
}

// tinycodeFolders are the places for skills and sub-agents. Later ones win.
func tinycodeFolders() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return slices.Compact([]string{filepath.Join(home, ".tinycode"), filepath.Join(wd, ".tinycode")}), nil
}

var goodName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// readTextFile reads a Markdown file that starts with a few settings:
//
//	---
//	name: release
//	description: How to make a release
//	---
//	The text...
//
// It knows only "key: value", where the value can go on in indented lines or be a
// list with "- " in front of each item. Real YAML has much more.
func readTextFile(path, name string) (head map[string]string, text string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, ok := strings.CutPrefix(content, "---\n")
	top, text, ok2 := strings.Cut(rest, "\n---")
	if !ok || !ok2 {
		return nil, "", fmt.Errorf("%s must start with a part between two --- lines", path)
	}
	head = map[string]string{"name": name}
	key := ""
	for _, line := range strings.Split(top, "\n") {
		k, value, found := strings.Cut(line, ":")
		item, isItem := strings.CutPrefix(strings.TrimSpace(line), "- ")
		switch {
		case isItem && key != "":
			head[key] = strings.TrimPrefix(head[key]+", "+strings.Trim(item, `"' `), ", ")
		case strings.HasPrefix(line, " ") && key != "":
			head[key] = strings.TrimSpace(head[key] + " " + strings.TrimSpace(line))
		case found:
			key, value = k, strings.TrimSpace(value)
			if value == ">" || value == "|" || value == ">-" || value == "|-" {
				value = ""
			}
			head[key] = strings.Trim(value, `"'`)
		}
	}
	if !goodName.MatchString(head["name"]) {
		return nil, "", fmt.Errorf("%s: a name can have only a-z, 0-9 and -", path)
	}
	if head["description"] == "" {
		return nil, "", fmt.Errorf("%s: the description is missing; without it the model cannot know when to use this", path)
	}
	return head, strings.TrimSpace(text), nil
}
