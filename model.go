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
	URL    string
	Key    string
	Name   string
	Tokens int     // tokens used so far, input and output
	Cost   float64 // US dollars spent so far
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
	body, err := json.Marshal(map[string]any{
		"model":    m.Name,
		"messages": messages,
		"tools":    toolSchemas(tools),
	})
	if err != nil {
		return nil, err
	}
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
			TotalTokens int     `json:"total_tokens"`
			Cost        float64 `json:"cost"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("OpenRouter: %s: unreadable response", resp.Status)
	}
	m.Tokens += out.Usage.TotalTokens
	m.Cost += out.Usage.Cost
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
