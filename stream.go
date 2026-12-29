package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// A streamed reply comes in many small pieces, one per line:
//
//	data: {"choices":[{"delta":{"content":"Hel"}}]}
//	data: {"choices":[{"delta":{"content":"lo"}}]}
//	data: [DONE]
//
// readStream shows the text as it arrives and joins the pieces into one message.

type apiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// piece is one line of the stream.
type piece struct {
	Error   *apiError `json:"error"`
	Choices []struct {
		Error        *apiError `json:"error"`
		FinishReason string    `json:"finish_reason"`
		Delta        struct {
			Content          string           `json:"content"`
			Reasoning        string           `json:"reasoning"`
			ReasoningDetails []map[string]any `json:"reasoning_details"`
			ToolCalls        []struct {
				Index int `json:"index"` // which call this piece belongs to
				ToolCall
			} `json:"tool_calls"`
			Annotations []struct {
				Source Source `json:"url_citation"`
			} `json:"annotations"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
}

// joined is the finished message, in the form that is sent back next time.
type joined struct {
	Role             string           `json:"role"`
	Content          any              `json:"content"` // text, or null
	Reasoning        string           `json:"reasoning,omitempty"`
	ReasoningDetails []map[string]any `json:"reasoning_details,omitempty"`
	ToolCalls        []ToolCall       `json:"tool_calls,omitempty"`
}

func readStream(body io.Reader, onText func(string)) (*Reply, Usage, error) {
	var (
		text, reasoning strings.Builder
		message         = joined{Role: "assistant"}
		reply           = &Reply{}
		usage           Usage
	)
	lines := bufio.NewReader(body)
	for {
		line, readErr := lines.ReadString('\n')
		data, isData := strings.CutPrefix(strings.TrimSpace(line), "data:")
		data = strings.TrimSpace(data)
		if isData && data != "[DONE]" {
			var p piece
			if err := json.Unmarshal([]byte(data), &p); err != nil {
				return nil, usage, fmt.Errorf("unreadable piece: %w", err)
			}
			reply.Pieces++
			if p.Usage != nil {
				usage = *p.Usage
			}
			if p.Error != nil {
				return nil, usage, errors.New(p.Error.Message)
			}
			for _, choice := range p.Choices {
				if choice.Error != nil {
					return nil, usage, errors.New(choice.Error.Message)
				}
				if choice.FinishReason != "" {
					reply.FinishReason = choice.FinishReason
				}
				if choice.Delta.Content != "" {
					text.WriteString(choice.Delta.Content)
					if onText != nil {
						onText(choice.Delta.Content)
					}
				}
				reasoning.WriteString(choice.Delta.Reasoning)
				for _, detail := range choice.Delta.ReasoningDetails {
					message.ReasoningDetails = joinReasoning(message.ReasoningDetails, detail)
				}
				for _, note := range choice.Delta.Annotations {
					if note.Source.URL != "" && !slices.Contains(reply.Sources, note.Source) {
						reply.Sources = append(reply.Sources, note.Source)
					}
				}
				for _, part := range choice.Delta.ToolCalls {
					if part.Index < 0 || part.Index > len(message.ToolCalls) {
						return nil, usage, errors.New("tool calls arrived in the wrong order")
					}
					if part.Index == len(message.ToolCalls) {
						message.ToolCalls = append(message.ToolCalls, ToolCall{Type: "function"})
					}
					call := &message.ToolCalls[part.Index]
					if part.ID != "" {
						call.ID = part.ID
					}
					call.Function.Name += part.Function.Name
					call.Function.Arguments += part.Function.Arguments
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, usage, readErr
		}
	}
	if reply.FinishReason == "" {
		return nil, usage, errors.New("the reply ended too early")
	}

	if reply.Content = text.String(); reply.Content != "" || len(message.ToolCalls) == 0 {
		message.Content = reply.Content
	}
	if len(message.ReasoningDetails) == 0 {
		message.Reasoning = reasoning.String()
	}
	reply.ToolCalls = message.ToolCalls
	raw, err := toJSON(message)
	reply.Raw = raw
	return reply, usage, err
}

// joinReasoning adds a piece of the model's reasoning. Some models check a
// signature on it, so it must go back exactly as they wrote it.
func joinReasoning(details []map[string]any, next map[string]any) []map[string]any {
	if len(details) > 0 && next["type"] != "reasoning.encrypted" {
		last := details[len(details)-1]
		if last["type"] == next["type"] && last["index"] == next["index"] && last["signature"] == nil {
			for key, value := range next {
				old, oldIsText := last[key].(string)
				more, moreIsText := value.(string)
				if (key == "text" || key == "summary") && oldIsText && moreIsText {
					last[key] = old + more
				} else if value != nil {
					last[key] = value
				}
			}
			return details
		}
	}
	return append(details, next)
}
