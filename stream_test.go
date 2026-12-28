package main

import (
	"strings"
	"testing"
)

func TestStreamIsJoined(t *testing.T) {
	stream := `data: {"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.text","index":0,"text":"think"}]}}]}
data: {"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.text","index":0,"text":"ing"}]}}]}
data: {"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.text","index":0,"signature":"SIGNED"}]}}]}
data: {"choices":[{"delta":{"content":"Hel"}}]}
data: {"choices":[{"delta":{"content":"lo"}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{\"path\":"}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"f\"}"}},{"index":1,"id":"b","function":{"name":"bash","arguments":"{}"}}]}}]}
data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":4}}
data: [DONE]`
	var live []string
	reply, usage, err := readStream(strings.NewReader(stream), func(s string) { live = append(live, s) })
	if err != nil {
		t.Fatal(err)
	}
	want := `{"role":"assistant","content":"Hello","reasoning_details":[{"index":0,"signature":"SIGNED","text":"thinking","type":"reasoning.text"}],` +
		`"tool_calls":[{"id":"a","type":"function","function":{"name":"read","arguments":"{\"path\":\"f\"}"}},{"id":"b","type":"function","function":{"name":"bash","arguments":"{}"}}]}`
	if string(reply.Raw) != want {
		t.Errorf("got  %s\nwant %s", reply.Raw, want)
	}
	if strings.Join(live, "|") != "Hel|lo" || usage.OutputTokens != 4 {
		t.Errorf("live %q, usage %+v", live, usage)
	}
}

func TestBrokenStreams(t *testing.T) {
	for name, stream := range map[string]string{
		"cut off":        `data: {"choices":[{"delta":{"content":"Hel"}}]}`,
		"error inside":   `data: {"error":{"message":"overloaded"},"choices":[{"delta":{},"finish_reason":"error"}]}`,
		"wrong order":    `data: {"choices":[{"delta":{"tool_calls":[{"index":3}]},"finish_reason":"stop"}]}`,
		"not JSON":       `data: {`,
		"nothing at all": ``,
	} {
		if _, _, err := readStream(strings.NewReader(stream), nil); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
