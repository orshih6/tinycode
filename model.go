package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

const openRouterURL = "https://openrouter.ai/api/v1/chat/completions"

// Model talks to OpenRouter, which offers models from many companies through one API.
type Model struct {
	URL  string
	Key  string
	Name string
	Cost float64 // US dollars spent so far

	Context int // tokens in the conversation at the last call
	Cached  int // how many of them the provider still had from the call before

	Show       func(text string) // if set, gets the text of every request and response
	calls      int
	toolsShown bool
}

// Request is the whole text that the provider gets. It sees nothing else.
type Request struct {
	Model    string            `json:"model"`
	Messages []json.RawMessage `json:"messages"`
	Tools    any               `json:"tools"`
}

// Message is a message that the harness writes. Role is "system", "user" or "tool".
type Message struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	ToolCallID string `json:"tool_call_id,omitempty"` // which call a "tool" message answers
}

// Reply is the model's answer: text, tool calls, or both.
type Reply struct {
	Content   string     `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls"`

	FinishReason string          `json:"-"`
	Raw          json.RawMessage `json:"-"` // sent back unchanged; some models put their reasoning in it
}

// ToolCall is the model asking the harness to run a tool.
type ToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // JSON inside a string
	} `json:"function"`
}

// Call sends the conversation and returns the model's next message.
func (m *Model) Call(ctx context.Context, messages []json.RawMessage, tools []Tool) (*Reply, error) {
	request := Request{Model: m.Name, Messages: messages, Tools: toolSchemas(tools)}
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
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	m.showJSON(fmt.Sprintf("◄── RESPONSE %d: %s", m.calls, resp.Status), data)

	type apiError struct {
		Message string `json:"message"`
	}
	var out struct {
		Error   *apiError `json:"error"`
		Choices []struct {
			Error        *apiError       `json:"error"`
			FinishReason string          `json:"finish_reason"`
			Message      json.RawMessage `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens  int     `json:"total_tokens"`
			Cost         float64 `json:"cost"`
			InputDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("OpenRouter: %s: unreadable response", resp.Status)
	}
	m.Cost += out.Usage.Cost
	if out.Usage.TotalTokens > 0 {
		m.Context = out.Usage.TotalTokens
		m.Cached = out.Usage.InputDetails.CachedTokens
	}
	// OpenRouter can report an error with status 200, so check the body as well.
	switch {
	case out.Error != nil:
		return nil, fmt.Errorf("OpenRouter: %s: %s", resp.Status, out.Error.Message)
	case resp.StatusCode != http.StatusOK || len(out.Choices) == 0:
		return nil, fmt.Errorf("OpenRouter: %s: no answer", resp.Status)
	case out.Choices[0].Error != nil:
		return nil, fmt.Errorf("OpenRouter: %s", out.Choices[0].Error.Message)
	}

	choice := out.Choices[0]
	reply := &Reply{FinishReason: choice.FinishReason, Raw: choice.Message}
	if err := json.Unmarshal(choice.Message, reply); err != nil {
		return nil, fmt.Errorf("OpenRouter: unreadable message: %w", err)
	}
	return reply, nil
}

// showRequest shows what is sent. The key is in a header, so it is never shown.
func (m *Model) showRequest(request Request, body []byte) {
	m.calls++
	if m.Show == nil {
		return
	}
	title := fmt.Sprintf("──► REQUEST %d: POST %s (%d bytes)", m.calls, m.URL, len(body))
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

func (m *Model) showJSON(title string, data []byte) {
	if m.Show == nil {
		return
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, bytes.TrimSpace(data), "", "  ") != nil {
		pretty.Reset()
		pretty.Write(data) // not JSON, for example an error page
	}
	m.Show("\n" + title + "\n" + pretty.String())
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
	var schemas []any
	for _, t := range tools {
		properties := map[string]any{}
		required := []string{}
		for _, p := range t.Params {
			properties[p.Name] = map[string]string{"type": "string", "description": p.Description}
			required = append(required, p.Name)
		}
		schemas = append(schemas, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  map[string]any{"type": "object", "properties": properties, "required": required},
			},
		})
	}
	return schemas
}
