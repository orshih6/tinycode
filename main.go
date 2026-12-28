// Tinycode is a very small coding agent for the terminal.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const systemPrompt = `You are a coding agent working in the user's terminal.
Look at the relevant files before you change them, make the smallest change that does the job, and check that it works.
Keep replies short. You can use simple Markdown, but no tables. The user has seen the output of your tools, so do not repeat it.

Working directory: %s
System: %s`

func main() {
	model := flag.String("model", "", "OpenRouter model to use, instead of the one in settings.json")
	show := flag.Bool("show", false, "print the text of every API request and response")
	yolo := flag.Bool("yolo", false, "run every tool without asking")
	goOn := flag.Bool("continue", false, "go on with the last chat of this folder")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: tinycode [flags] [prompt]\n\nWith a prompt: do it and exit. Without: start a chat.")
		flag.PrintDefaults()
	}
	flag.Parse()

	screen := newScreen(os.Stdout, isTerminal(os.Stdout))
	if err := start(screen, *model, *show, *yolo, *goOn, strings.Join(flag.Args(), " ")); err != nil {
		newScreen(os.Stderr, isTerminal(os.Stderr)).Error(err)
		os.Exit(1)
	}
}

func start(screen *Screen, model string, show, yolo, goOn bool, prompt string) error {
	input := newInput(screen)
	approver := &Approver{input: input, yolo: yolo}
	settings, key, err := setup(model, func(question string) bool { return approver.trustProject(screen, question) })
	if err != nil {
		return err
	}
	os.Unsetenv("OPENROUTER_API_KEY") // so that commands the model runs cannot read it

	folders, err := tinycodeFolders()
	if err != nil {
		return err
	}
	agent := &Agent{
		model:    &Model{URL: openRouterURL, Key: key, Name: settings.Model, Meter: &Meter{}},
		settings: settings,
		approver: approver,
		screen:   screen,
		system:   buildSystemPrompt,
		jobs:     &Jobs{},
	}
	if agent.skills, err = loadSkills(folders); err != nil {
		return err
	}
	if agent.helpers, err = loadHelpers(folders); err != nil {
		return err
	}
	agent.model.Note = screen.Note
	mcpTools, stopMCP := startMCP(settings.MCPServers, screen.Note)
	agent.tools = allTools(agent)
	agent.offer(mcpTools)
	stop := func() {
		agent.jobs.stopAll()
		stopMCP()
	}
	defer stop()
	closed := make(chan os.Signal, 1) // for example, you have closed the window
	signal.Notify(closed, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-closed
		stop()
		input.restore()
		os.Exit(1)
	}()
	if show {
		agent.model.Show = screen.API
	}
	if err := agent.newChat(); err != nil {
		return err
	}
	if goOn {
		if err := agent.resumeNumber(""); err != nil {
			return err
		}
	}

	if prompt != "" {
		return agent.ask(prompt)
	}
	screen.Print(fmt.Sprintf("tinycode · %s · /help lists the commands", settings.Model))
	var extras []string
	for _, e := range []struct {
		n    int
		word string
	}{{len(agent.skills), "skill"}, {len(agent.helpers), "special helper"}, {len(mcpTools), "MCP tool"}} {
		if e.n > 0 {
			extras = append(extras, plural(e.n, e.word))
		}
	}
	if len(extras) > 0 {
		screen.Note(strings.Join(extras, ", "))
	}
	(&Chat{agent: agent, input: input}).loop()
	return nil
}

// setup loads the settings and finds the key. The -model flag wins over the files.
func setup(model string, ask func(string) bool) (Settings, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Settings{}, "", err
	}
	wd, err := os.Getwd()
	if err != nil {
		return Settings{}, "", err
	}
	settings, err := loadSettings(home, wd, ask)
	if err != nil {
		return Settings{}, "", err
	}
	if model != "" {
		settings.Model = model
	}
	key, err := settings.apiKey()
	return settings, key, err
}

// buildSystemPrompt puts together everything the model should know from the start:
// the rules above, your own instructions, the project's instructions, and the memory.
func buildSystemPrompt() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	prompt := fmt.Sprintf(systemPrompt, wd, runtime.GOOS)
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if data, err := os.ReadFile(filepath.Join(home, ".tinycode", "AGENTS.md")); err == nil {
		prompt += "\n\nThe user's instructions for every project:\n\n" + string(data)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if data, err := os.ReadFile(name); err == nil {
			prompt += "\n\nInstructions for this project, from " + name + ":\n\n" + string(data)
			break
		}
	}
	facts, err := memory()
	if err != nil {
		return "", err
	}
	if facts != "" {
		prompt += "\n\nFacts you saved in earlier chats:\n\n" + facts
	}
	return prompt, nil
}

// isTerminal reports whether to use colors. NO_COLOR turns them off everywhere.
func isTerminal(f *os.File) bool {
	return isCharDevice(f) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}
