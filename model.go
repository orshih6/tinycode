package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const openRouterURL = "https://openrouter.ai/api/v1/chat/completions"

// Model talks to OpenRouter, which offers models from many companies through one API.
type Model struct {
	URL   string
	Key   string
	Name  string
	Meter *Meter // shared with the sub-agents

	Context int // tokens in the conversation at the last call
	Cached  int // how many of them the provider still had from the call before

	Note  func(text string) // if set, gets messages for the user, for example "trying again"
	known []ModelInfo       // all models, after we have asked for them

	Show       func(text string) // if set, gets the text of every request and response
	number     int               // of the current call
	toolsShown bool
}

// Meter counts the calls and the money of the main agent and all its sub-agents.
// Sub-agents can run at the same time, so it needs a lock.
type Meter struct {
	mu    sync.Mutex
	calls int
	cost  float64 // US dollars
}

func (m *Meter) next() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	return m.calls
}

func (m *Meter) add(cost float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cost += cost
}

func (m *Meter) Cost() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cost
}

// Request is the whole text that the provider gets. It sees nothing else.
type Request struct {
	Model    string            `json:"model"`
	Stream   bool              `json:"stream"`
	Messages []json.RawMessage `json:"messages"`
	Tools    any               `json:"tools"`

	CacheControl *CacheControl `json:"cache_control,omitempty"`
}

// CacheControl asks the provider to keep the start of the list for a few minutes.
// Most providers do that by themselves. Anthropic does it only if you ask, because
// writing to its cache costs 25% more; reading from it costs 90% less.
type CacheControl struct {
	Type string `json:"type"`
}

func cacheFor(model string) *CacheControl {
	if strings.HasPrefix(strings.TrimPrefix(model, "~"), "anthropic/") {
		return &CacheControl{Type: "ephemeral"}
	}
	return nil
}

// Message is a message that the harness writes. Role is "system", "user" or "tool".
type Message struct {
	Role       string `json:"role"`
	ToolCallID string `json:"tool_call_id,omitempty"` // which call a "tool" message answers
	Content    string `json:"content"`
}

// Reply is the model's answer: text, tool calls, or both.
type Reply struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
	Raw          json.RawMessage // the whole message, sent back unchanged next time
	Pieces       int             // how many pieces it arrived in
	Sources      []Source        // web pages, see websearch.go
}

// ToolCall is the model asking the harness to run a tool.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // JSON inside a string
	} `json:"function"`
}

// Usage is what a call cost.
type Usage struct {
	InputTokens  int     `json:"prompt_tokens"`
	OutputTokens int     `json:"completion_tokens"`
	Cost         float64 `json:"cost"`
	InputDetails struct {
		CachedTokens int `json:"cached_tokens"`                // read from the cache
		WrittenCache int `json:"cache_write_tokens,omitempty"` // saved for the next call
	} `json:"prompt_tokens_details"`
}

// callOnce sends the conversation. Call, in retry.go, calls it again if that can help.
func (m *Model) callOnce(ctx context.Context, messages []json.RawMessage, tools []Tool, onText func(string)) (*Reply, error) {
	return m.send(ctx, Request{Model: m.Name, Stream: true, Messages: messages, Tools: toolSchemas(tools), CacheControl: cacheFor(m.Name)}, onText)
}

// send makes one HTTP request.
func (m *Model) send(ctx context.Context, request Request, onText func(string)) (*Reply, error) {
	body, err := toJSON(request)
	if err != nil {
		return nil, err
	}
	m.showRequest(request, body)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+m.Key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err // stopped, or no answer in 10 minutes
		}
		return nil, tryAgain{err, 0}
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return nil, m.readError(resp) // an error comes as normal JSON, not as a stream
	}

	reply, usage, err := readStream(resp.Body, onText)
	m.Meter.add(usage.Cost)
	if err != nil {
		err = fmt.Errorf("OpenRouter: %w", err)
		if ctx.Err() != nil {
			return nil, err
		}
		return nil, tryAgain{err, 0}
	}
	if usage.InputTokens > 0 {
		m.Context = usage.InputTokens + usage.OutputTokens
		m.Cached = usage.InputDetails.CachedTokens
	}
	m.showReply(reply, usage)
	return reply, nil
}

func (m *Model) readError(resp *http.Response) error {
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	m.showJSON(fmt.Sprintf("◄── RESPONSE %d: %s", m.number, resp.Status), data)
	var out struct {
		Error apiError `json:"error"`
	}
	if json.Unmarshal(data, &out) != nil || out.Error.Message == "" {
		out.Error.Message = "no answer"
	}
	err = fmt.Errorf("OpenRouter: %s: %s", resp.Status, out.Error.Message)
	if temporary(resp.StatusCode) || temporary(out.Error.Code) { // the status can be 200 also for an error
		return tryAgain{err, retryAfter(resp.Header)}
	}
	return err
}

// showRequest shows what is sent. The key is in a header, so it is never shown.
func (m *Model) showRequest(request Request, body []byte) {
	m.number = m.Meter.next()
	if m.Show == nil {
		return
	}
	title := fmt.Sprintf("──► REQUEST %d: POST %s (%d bytes)", m.number, m.URL, len(body))
	if m.toolsShown {
		// The tools are sent every time, but they are long and never change.
		request.Tools = "(sent again in full, the same as before)"
		if short, err := toJSON(request); err == nil {
			body = short
		}
	}
	m.toolsShown = true
	m.showJSON(title, body)
}

func (m *Model) showReply(reply *Reply, usage Usage) {
	data, err := toJSON(map[string]any{"finish_reason": reply.FinishReason, "message": reply.Raw, "usage": usage})
	if err != nil {
		return
	}
	m.showJSON(fmt.Sprintf("◄── RESPONSE %d: joined from %d pieces", m.number, reply.Pieces), data)
}

func (m *Model) showJSON(title string, data []byte) {
	if m.Show == nil {
		return
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, bytes.TrimSpace(data), "", "  ") != nil {
		pretty.Reset()
		pretty.Write(data) // not JSON, for example an error page
	}
	m.Show(title + "\n" + imageData.ReplaceAllString(pretty.String(), "$1…"))
}

// toJSON is json.Marshal, but keeps <, > and & readable.
func toJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(v)
	return bytes.TrimSpace(buf.Bytes()), err
}

// toolSchemas describes the tools to the model. This is all it knows about them.
func toolSchemas(tools []Tool) []any {
	schemas := []any{}
	for _, t := range tools {
		if t.Schema != nil { // an MCP tool brings its own
			schemas = append(schemas, toolSchema(t, t.Schema))
			continue
		}
		properties := map[string]any{}
		required := []string{}
		for _, p := range t.Params {
			kind := "string"
			if p.Number {
				kind = "integer"
			}
			properties[p.Name] = map[string]string{"type": kind, "description": p.Description}
			if !p.Optional {
				required = append(required, p.Name)
			}
		}
		schemas = append(schemas, toolSchema(t, map[string]any{"type": "object", "properties": properties, "required": required}))
	}
	return schemas
}

func toolSchema(t Tool, parameters any) any {
	return map[string]any{
		"type":     "function",
		"function": map[string]any{"name": t.Name, "description": t.Description, "parameters": parameters},
	}
}
