package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
)

const help = `/show         show or hide the text of every API call
/expand [n]   show a tool call in full
/undo         take back the last file change
/rewind [n]   go back to before one of your requests, files too; without n, list them
/NAME [text]  use the skill NAME
/todo         show the plan
/compact      replace the conversation with a summary
/clear        start a new chat
/sessions     list the saved chats of this folder
/resume [n]   go on with a saved chat; 1 is the newest
/exit         quit
Ctrl-C        stop the current turn`

// Without this note the model goes on with the stopped work in the next turn.
const stoppedNote = "[I stopped you here. Do not go on with this unless I ask.]"

// Chat reads what the user types and gives it to the agent.
type Chat struct {
	agent *Agent
	lines <-chan string
}

func (c *Chat) loop() {
	for {
		line, ok := c.readPrompt()
		if !ok {
			return
		}
		command, argument, _ := strings.Cut(strings.TrimSpace(line), " ")
		if command == "/exit" {
			return
		}
		err := c.run(command, strings.TrimSpace(argument), line)
		if errors.Is(err, context.Canceled) {
			c.agent.screen.Note("[stopped]")
		} else if err != nil {
			c.agent.screen.Error(err)
		}
	}
}

func (c *Chat) run(command, argument, line string) error {
	a := c.agent
	switch command {
	case "":
		return nil
	case "/help":
		a.screen.Print(help)
		return nil
	case "/show":
		if a.model.Show == nil {
			a.model.Show = a.screen.API
			a.screen.Note("[API calls are shown from now on; /show again hides them]")
		} else {
			a.model.Show = nil
			a.screen.Note("[API calls are hidden]")
		}
		return nil
	case "/expand":
		return a.expand(argument)
	case "/undo":
		path, err := a.undo()
		if err != nil {
			return err
		}
		a.screen.Note("[" + path + " is as it was before]")
		return a.save()
	case "/rewind":
		if argument == "" {
			return a.listCheckpoints()
		}
		number, _ := strconv.Atoi(argument)
		point, err := a.rewind(number)
		if err != nil {
			return err
		}
		a.screen.Note("[back to before: " + point.Prompt + "]")
		return a.save()
	case "/todo":
		if a.todo == "" {
			return errors.New("there is no plan yet")
		}
		a.screen.Print(a.todo)
		return nil
	case "/compact":
		return a.turn(func(ctx context.Context) error { return a.compact(ctx, 0) })
	case "/clear":
		if err := a.newChat(); err != nil {
			return err
		}
		a.screen.Note("[new chat]")
		return nil
	case "/sessions":
		return a.listSessions()
	case "/resume":
		return a.resumeNumber(argument)
	}
	if skill, ok := findSkill(a.skills, strings.TrimPrefix(command, "/")); ok && strings.HasPrefix(command, "/") {
		return a.askWith(line, skill.use()+"\n\nMy request: "+cmp.Or(argument, "follow these instructions now."))
	}
	if strings.HasPrefix(command, "/") && !strings.Contains(command[1:], "/") {
		return fmt.Errorf("there is no command %s; /help lists them", command)
	}
	return a.ask(line)
}

// newChat empties everything that belongs to one chat.
func (a *Agent) newChat() error {
	system, err := a.system()
	if err != nil {
		return err
	}
	a.messages, a.request, a.todo, a.answer = nil, "", "", ""
	a.runs, a.changes, a.points, a.session, a.title = nil, nil, nil, "", ""
	a.model.Context, a.model.Cached = 0, 0
	a.add(Message{Role: "system", Content: system})
	return nil
}

func (a *Agent) ask(prompt string) error { return a.askWith(prompt, prompt) }

// askWith sends prompt to the model. title is what you typed, for the lists.
func (a *Agent) askWith(title, prompt string) error {
	title = oneLine(title, 60)
	a.checkpoint(title)
	if a.title == "" {
		a.title = title
	}
	return a.turn(func(ctx context.Context) error {
		err := a.Run(ctx, prompt)
		if ctx.Err() != nil {
			a.add(Message{Role: "user", Content: stoppedNote})
		}
		return err
	})
}

// turn runs one piece of work and saves the chat. Ctrl-C stops the work, not the program.
func (a *Agent) turn(work func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := work(ctx)
	a.screen.EndText()
	if ctx.Err() != nil {
		err = context.Canceled
	}
	if a.model.Context > 0 {
		a.screen.Note(fmt.Sprintf("[context %d tokens, %d from cache · $%.4f so far]", a.model.Context, a.model.Cached, a.model.Meter.Cost()))
	}
	return errors.Join(err, a.save())
}

func (a *Agent) expand(number string) error {
	n := len(a.runs)
	if number != "" {
		n, _ = strconv.Atoi(number)
	}
	if n < 1 || n > len(a.runs) {
		return fmt.Errorf("no such call; there are %d so far", len(a.runs))
	}
	a.screen.Print(a.runs[n-1].full(n))
	return nil
}

func (a *Agent) listSessions() error {
	found, err := sessions()
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return errors.New("there are no saved chats in this folder")
	}
	for i, s := range found[:min(len(found), 10)] {
		a.screen.Print(fmt.Sprintf("%2d  %s  %s", i+1, s.Saved.Format("2 Jan 15:04"), s.Title))
	}
	return nil
}

func (a *Agent) listCheckpoints() error {
	if len(a.points) == 0 {
		return errors.New("there is nothing to go back to; requests from before a restart are not in the list")
	}
	for n := min(len(a.points), 10); n > 0; n-- {
		a.screen.Print(fmt.Sprintf("%2d  %s", n, a.points[len(a.points)-n].Prompt))
	}
	return nil
}

func (a *Agent) resumeNumber(number string) error {
	n := 1
	if number != "" {
		n, _ = strconv.Atoi(number)
	}
	s, err := a.resume(n)
	if err != nil {
		return err
	}
	a.screen.Note(fmt.Sprintf("[going on with %q, %d messages]", s.Title, len(s.Messages)))
	return nil
}

// readPrompt waits for a line. What the user types has its own color.
func (c *Chat) readPrompt() (string, bool) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	color, normal := "", ""
	if c.agent.screen.color {
		color, normal = you, reset
	}
	fmt.Fprint(c.agent.screen.w, "\n"+color+"> ")
	defer fmt.Fprint(c.agent.screen.w, normal)
	select {
	case <-ctx.Done():
		fmt.Fprintln(c.agent.screen.w)
		return "", false
	case line, ok := <-c.lines:
		return line, ok
	}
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

// Approver asks the user before a tool runs. No answer means no.
type Approver struct {
	lines   <-chan string
	yolo    bool
	mu      sync.Mutex      // sub-agents can ask at the same time
	trusted map[string]bool // tools with the answer "always"
}

func (p *Approver) trusts(tool string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.yolo || p.trusted[tool]
}

// trustProject asks about a project's settings. Even -yolo does not answer this one.
func (p *Approver) trustProject(s *Screen, question string) bool {
	s.Print(question)
	fmt.Fprint(s.w, s.style(yellow, "  trust it? [y]es / [n]o: "))
	answer := strings.ToLower(strings.TrimSpace(<-p.lines))
	return answer == "y" || answer == "yes"
}

// ask is called by Screen.Tool, which holds the lock of the screen until we return.
func (p *Approver) ask(ctx context.Context, s *Screen, tool string) bool {
	if p.trusts(tool) {
		return true // another sub-agent got the answer "always" while this one waited
	}
	fmt.Fprint(s.w, s.style(dim, s.indent)+s.style(yellow, fmt.Sprintf("  allow? [y]es / [n]o / [a]lways allow %s: ", tool)))
	select {
	case <-ctx.Done():
		fmt.Fprintln(s.w)
		return false
	case answer := <-p.lines:
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "a", "always":
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.trusted == nil {
				p.trusted = map[string]bool{}
			}
			p.trusted[tool] = true
			return true
		case "y", "yes":
			return true
		}
		return false
	}
}
