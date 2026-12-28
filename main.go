// Tinycode is a very small coding agent for the terminal.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
)

const systemPrompt = `You are a coding agent working in the user's terminal.
Look at the relevant files before you change them, make the smallest change that does the job, and check that it works.
Keep replies short and in plain text.

Working directory: %s
System: %s`

const help = `/show        show or hide the text of every API call
/expand [n]  show a tool call in full
/compact     replace the conversation with a summary
/clear       start a new chat
/exit        quit
Ctrl-C       stop the current turn`

func main() {
	model := flag.String("model", "", "OpenRouter model to use, instead of the one in settings.json")
	show := flag.Bool("show", false, "print the text of every API request and response")
	yolo := flag.Bool("yolo", false, "run every tool without asking")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: tinycode [flags] [prompt]\n\nWith a prompt: do it and exit. Without: start a chat.")
		flag.PrintDefaults()
	}
	flag.Parse()

	settings, key, err := setup(*model)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	os.Unsetenv("OPENROUTER_API_KEY") // so that commands the model runs cannot read it

	lines := readLines()
	agent := &Agent{
		model:    &Model{URL: openRouterURL, Key: key, Name: settings.Model},
		settings: settings,
		tools:    defaultTools(),
		approve:  approver(lines, *yolo),
		print:    func(text string) { fmt.Println(printable(text)) },
	}
	if *show {
		agent.model.Show = agent.print
	}
	reset := func() error { // starts a new chat, with the memory as it is now
		system, err := buildSystemPrompt()
		if err != nil {
			return err
		}
		agent.messages = []json.RawMessage{}
		agent.runs = nil
		agent.model.Context = 0
		agent.add(Message{Role: "system", Content: system})
		return nil
	}
	if err := reset(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	ask := func(prompt string) error {
		return runTurn(agent, func(ctx context.Context) error { return agent.Run(ctx, prompt) })
	}

	if flag.NArg() > 0 {
		if err := ask(strings.Join(flag.Args(), " ")); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		return
	}

	fmt.Printf("tinycode · %s · /help lists the commands\n", settings.Model)
	for {
		fmt.Print("\n> ")
		line, ok := <-lines
		if !ok {
			fmt.Println()
			return
		}
		line = strings.TrimSpace(line)
		if number, ok := strings.CutPrefix(line, "/expand"); ok {
			expand(agent, strings.TrimSpace(number))
			continue
		}
		err := error(nil)
		switch line {
		case "":
		case "/help":
			fmt.Println(help)
		case "/exit":
			return
		case "/show":
			if agent.model.Show == nil {
				agent.model.Show = agent.print
				fmt.Println("API calls are shown from now on; /show again hides them")
			} else {
				agent.model.Show = nil
				fmt.Println("API calls are hidden")
			}
		case "/clear":
			if err = reset(); err == nil {
				fmt.Println("cleared")
			}
		case "/compact":
			err = runTurn(agent, agent.compact)
		default:
			err = ask(line)
		}
		if errors.Is(err, context.Canceled) {
			fmt.Println("\nstopped")
		} else if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
		}
	}
}

// expand prints one tool call in full: the given number, or else the last one.
func expand(a *Agent, number string) {
	n := len(a.runs)
	if number != "" {
		n, _ = strconv.Atoi(number)
	}
	if n < 1 || n > len(a.runs) {
		fmt.Printf("no such call; there are %d so far\n", len(a.runs))
		return
	}
	a.print(a.runs[n-1].full(n))
}

// setup loads the settings and finds the key. The -model flag wins over the files.
func setup(model string) (Settings, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Settings{}, "", err
	}
	wd, err := os.Getwd()
	if err != nil {
		return Settings{}, "", err
	}
	settings, err := loadSettings(home, wd)
	if err != nil {
		return Settings{}, "", err
	}
	if model != "" {
		settings.Model = model
	}
	key, err := settings.apiKey()
	return settings, key, err
}

// runTurn runs one piece of work; Ctrl-C stops the work, not the program.
func runTurn(a *Agent, work func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := work(ctx)
	if a.model.Context > 0 {
		fmt.Printf("  [context %d tokens, %d from cache · $%.4f so far]\n", a.model.Context, a.model.Cached, a.model.Cost)
	}
	if ctx.Err() != nil {
		return context.Canceled
	}
	return err
}

// buildSystemPrompt adds the project's own AGENTS.md or CLAUDE.md, and the memory.
func buildSystemPrompt() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	prompt := fmt.Sprintf(systemPrompt, wd, runtime.GOOS)
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if data, err := os.ReadFile(name); err == nil {
			prompt += "\n\nProject instructions from " + name + ":\n\n" + string(data)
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

// readLines is the only reader of stdin; the chat and the approvals share it.
func readLines() <-chan string {
	lines := make(chan string)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	return lines
}

// approver asks the user before a tool runs. No answer means no.
func approver(lines <-chan string, yolo bool) func(context.Context, string, string) bool {
	allowed := map[string]bool{}
	return func(ctx context.Context, tool, detail string) bool {
		if yolo || allowed[tool] {
			fmt.Printf("● %s %s\n", tool, collapse(detail, ""))
			return true
		}
		// Show all of it: nobody should approve something they cannot see.
		fmt.Printf("● %s %s\n", tool, detail)
		fmt.Printf("  allow? [y]es / [n]o / [a]lways allow %s: ", tool)
		select {
		case <-ctx.Done():
			return false
		case answer := <-lines:
			switch strings.ToLower(strings.TrimSpace(answer)) {
			case "a":
				allowed[tool] = true
				return true
			case "y", "yes":
				return true
			}
			return false
		}
	}
}
