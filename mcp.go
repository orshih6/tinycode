package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// MCP is a standard way to get tools from another program, the "server". It could
// be for GitHub, a browser or a database. We start the program and talk to it
// through its stdin and stdout, one line of JSON for each message.
//
// There are two kinds of servers. New ones (2026-07-28) want the version in every
// request. Older ones want a greeting, "initialize", at the start. We can do both.
const (
	mcpNew        = "2026-07-28"
	mcpOld        = "2025-11-25"
	mcpStart      = time.Minute // npx may have to download the server first
	mcpProbe      = 20 * time.Second
	mcpCall       = 5 * time.Minute
	maxMCPSchemas = 6000 // bytes, about 1500 tokens
	mcpVersion    = "io.modelcontextprotocol/protocolVersion"
)

// MCPConfig says how to start a server. It has the same form as in Claude Code.
type MCPConfig struct {
	Type    string            `json:"type,omitempty"` // only "stdio"
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

type MCPServer struct {
	name   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stderr *lastBytes
	meta   map[string]any // sent with every request to a new server; nil for an old one
	ended  chan struct{}  // closed when the server's output has ended

	writing sync.Mutex // one message after the other
	mu      sync.Mutex // for the two below
	number  int
	waiting map[string]chan mcpMessage // requests without an answer yet
}

type mcpMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *mcpError) Error() string { return e.Message }

// startMCP starts all servers at the same time and returns their tools. A server
// that does not work is only a warning: the others are still useful.
func startMCP(configs map[string]MCPConfig, warn func(string)) (tools []Tool, stop func()) {
	names := slices.Sorted(maps.Keys(configs)) // always the same order, or the provider's cache is lost
	servers := make([]*MCPServer, len(names))
	found := make([][]Tool, len(names))
	problems := make([]error, len(names))
	var group sync.WaitGroup
	for i, name := range names {
		group.Go(func() {
			server, err := newMCPServer(name, configs[name])
			if err == nil {
				servers[i] = server
				ctx, cancel := context.WithTimeout(context.Background(), mcpStart)
				defer cancel()
				if err = server.greet(ctx); err == nil {
					found[i], err = server.tools(ctx)
				}
				if err != nil && server.stderr.String() != "" {
					err = fmt.Errorf("%w\n%s", err, server.stderr)
				}
			}
			problems[i] = err
		})
	}
	group.Wait()
	for i, err := range problems {
		if err != nil {
			warn(fmt.Sprintf("[the MCP server %s does not work: %v]", names[i], err))
		}
	}
	return slices.Concat(found...), func() {
		for _, server := range servers {
			if server != nil {
				server.stop()
			}
		}
	}
}

func newMCPServer(name string, config MCPConfig) (*MCPServer, error) {
	s := &MCPServer{name: name, stderr: &lastBytes{limit: 1000}, ended: make(chan struct{}), waiting: map[string]chan mcpMessage{}}
	s.cmd = exec.Command(config.Command, config.Args...)
	s.cmd.Env = os.Environ()
	for key, value := range config.Env {
		s.cmd.Env = append(s.cmd.Env, key+"="+value)
	}
	s.cmd.Stderr = s.stderr
	s.cmd.WaitDelay = time.Second // do not wait longer for a program that the server has left behind
	// Own process group: Ctrl-C stops the current turn, not the servers.
	s.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var err error
	if s.stdin, err = s.cmd.StdinPipe(); err != nil {
		return nil, err
	}
	stdout, err := s.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := s.cmd.Start(); err != nil {
		return nil, err
	}
	go s.read(stdout)
	return s, nil
}

// greet finds out which kind of server this is.
func (s *MCPServer) greet(ctx context.Context) error {
	client := map[string]any{"name": "tinycode", "version": "1"}
	s.meta = map[string]any{
		mcpVersion:                                   mcpNew,
		"io.modelcontextprotocol/clientInfo":         client,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	probe, cancel := context.WithTimeout(ctx, mcpProbe)
	defer cancel()
	result, err := s.call(probe, "server/discover", map[string]any{})
	if err == nil {
		var info struct {
			Versions []string `json:"supportedVersions"`
		}
		if err := json.Unmarshal(result, &info); err != nil {
			return err
		}
		if !slices.Contains(info.Versions, mcpNew) {
			return fmt.Errorf("it speaks only MCP %v", info.Versions)
		}
		return nil
	}
	var refused *mcpError
	if errors.As(err, &refused) && refused.Code == -32022 {
		return fmt.Errorf("%w: %s", err, refused.Data) // new, but another version than ours
	}

	// Any other error, or no answer: it is an old server.
	s.meta = nil
	if _, err := s.call(ctx, "initialize", map[string]any{
		"protocolVersion": mcpOld, "capabilities": map[string]any{}, "clientInfo": client,
	}); err != nil {
		return err
	}
	return s.send(ctx, mcpMessage{Method: "notifications/initialized"})
}

var notInNames = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// tools asks for the server's tools and turns them into ours.
func (s *MCPServer) tools(ctx context.Context) ([]Tool, error) {
	var tools []Tool
	params := map[string]any{}
	for {
		result, err := s.call(ctx, "tools/list", params)
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(result, &page); err != nil {
			return nil, err
		}
		for _, t := range page.Tools {
			// The server's name goes in front, so that two servers can have the same tool.
			full := notInNames.ReplaceAllString("mcp__"+s.name+"__"+t.Name, "_")
			if len(full) > 64 {
				return nil, fmt.Errorf("the tool name %s is too long; give the server a shorter name", full)
			}
			tools = append(tools, Tool{
				Name:          full,
				Description:   t.Description,
				Schema:        t.InputSchema,
				NeedsApproval: always, // we cannot know what it does
				Run:           func(ctx context.Context, args Args) (string, error) { return s.use(ctx, t.Name, args["json"]) },
				Title:         func(args Args) string { return args["json"] },
			})
		}
		if page.NextCursor == "" {
			return tools, nil
		}
		params = map[string]any{"cursor": page.NextCursor}
	}
}

// use runs one tool on the server and returns its text.
func (s *MCPServer) use(ctx context.Context, tool, arguments string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpCall)
	defer cancel()
	result, err := s.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": json.RawMessage(arguments)})
	if err != nil {
		return "", err
	}
	var out struct {
		ResultType string `json:"resultType"`
		Content    []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Resource struct {
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(result, &out); err != nil {
		return "", err
	}
	if out.ResultType != "" && out.ResultType != "complete" {
		return "", fmt.Errorf("the server answered with %q, which tinycode does not support", out.ResultType)
	}
	var texts []string
	for _, c := range out.Content {
		switch {
		case c.Type == "text":
			texts = append(texts, c.Text)
		case c.Resource.Text != "":
			texts = append(texts, c.Resource.Text)
		default:
			texts = append(texts, "["+c.Type+" left out: tinycode knows only text]")
		}
	}
	text := strings.Join(texts, "\n")
	if out.IsError {
		return "", errors.New(text)
	}
	return text, nil
}

// call sends a request and waits for the answer with the same number.
func (s *MCPServer) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	if s.meta != nil {
		params["_meta"] = s.meta
	}
	answer := make(chan mcpMessage, 1)
	s.mu.Lock()
	s.number++
	id := fmt.Sprint(s.number)
	s.waiting[id] = answer
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.waiting, id)
		s.mu.Unlock()
	}()

	if err := s.send(ctx, mcpMessage{ID: json.RawMessage(id), Method: method, Params: params}); ctx.Err() != nil {
		return nil, ctx.Err()
	} else if err != nil {
		return nil, fmt.Errorf("the server has stopped: %w", err)
	}
	select {
	case m := <-answer:
		if m.Error != nil {
			return nil, m.Error
		}
		return m.Result, nil
	case <-s.ended:
		return nil, errors.New("the server has stopped")
	case <-ctx.Done():
		go s.send(context.Background(), mcpMessage{Method: "notifications/cancelled", Params: map[string]any{"requestId": json.RawMessage(id)}})
		return nil, ctx.Err()
	}
}

// send writes one message. A server that does not read lets us wait, maybe forever,
// so the writing happens on the side and ctx (Ctrl-C) can end the waiting.
func (s *MCPServer) send(ctx context.Context, m mcpMessage) error {
	m.Version = "2.0"
	line, err := toJSON(m)
	if err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		s.writing.Lock()
		defer s.writing.Unlock()
		_, err := s.stdin.Write(append(line, '\n'))
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// read gives each answer to the call that waits for it.
func (s *MCPServer) read(stdout io.Reader) {
	defer close(s.ended)
	lines := bufio.NewReader(stdout)
	for {
		line, err := lines.ReadBytes('\n')
		var m mcpMessage
		if json.Unmarshal(bytes.TrimSpace(line), &m) == nil {
			s.receive(m)
		}
		if err != nil {
			return
		}
	}
}

func (s *MCPServer) receive(m mcpMessage) {
	if m.Method == "" {
		s.mu.Lock()
		answer := s.waiting[string(m.ID)]
		delete(s.waiting, string(m.ID))
		s.mu.Unlock()
		if answer != nil {
			answer <- m
		}
		return
	}
	if len(m.ID) == 0 {
		return // a notification, for example about progress
	}
	// Old servers can ask us something too. We only answer "are you there?".
	reply := mcpMessage{ID: m.ID, Error: &mcpError{Code: -32601, Message: "not supported"}}
	if m.Method == "ping" {
		reply = mcpMessage{ID: m.ID, Result: json.RawMessage("{}")}
	}
	go s.send(context.Background(), reply) // on the side: the next answers must not wait for it
}

// stop closes the server's input, which tells it to end, and does not wait forever.
func (s *MCPServer) stop() {
	s.stdin.Close()
	select {
	case <-s.ended:
	case <-time.After(2 * time.Second):
	}
	_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL) // and whatever it has started
	_ = s.cmd.Wait()
}

// offer adds the MCP tools to the agent. Every description is sent with every
// request, so with many tools only their names are sent, and the model loads the
// ones it needs. It is the same idea as a skill.
func (a *Agent) offer(mcp []Tool) {
	a.mcp = mcp
	schemas, _ := toJSON(toolSchemas(mcp))
	if len(schemas) <= maxMCPSchemas {
		a.tools = append(a.tools, mcp...)
		return
	}
	description := "Load tools before you can use them. These are available:"
	for _, t := range mcp {
		description += "\n- " + t.Name + ": " + oneLine(t.Description, 80)
	}
	a.tools = append(a.tools, Tool{
		Name:          "load_tools",
		Description:   description,
		Params:        []Param{{Name: "names", Description: "Names of the tools you need now, with commas between them"}},
		NeedsApproval: never,
		Run:           func(_ context.Context, args Args) (string, error) { return a.loadTools(args["names"]) },
		Title:         func(args Args) string { return args["names"] },
	})
}

// loadTools puts tools into the list that is sent. This costs the provider's cache
// once, because the tools stand before the messages.
func (a *Agent) loadTools(names string) (string, error) {
	var loaded []Tool
	for _, name := range strings.FieldsFunc(names, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		tool, ok := findTool(a.mcp, name)
		if !ok {
			return "", fmt.Errorf("there is no tool named %q", name)
		}
		if _, have := findTool(append(a.tools, loaded...), name); !have {
			loaded = append(loaded, tool)
		}
	}
	a.tools = append(a.tools, loaded...)
	a.model.toolsShown = false // so that /show prints the new list
	return "You can call them now.", nil
}

// lastBytes keeps the end of what a program writes.
type lastBytes struct {
	limit int
	mu    sync.Mutex
	data  []byte
}

func (b *lastBytes) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	b.data = b.data[max(0, len(b.data)-b.limit):]
	return len(p), nil
}

func (b *lastBytes) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(b.data), ""))
}
