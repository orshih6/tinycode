# Streaming

**The idea:** a model writes one small piece at a time. Without streaming you wait until everything is ready. With streaming each piece is sent at once, so you see the text while it is being written. The total time and the price are the same.

## The big picture

```mermaid
sequenceDiagram
    participant H as tinycode
    participant P as OpenRouter
    H->>P: request with "stream": true
    P-->>H: "Let me"
    Note over H: print it
    P-->>H: " read that"
    Note over H: print it
    P-->>H: a tool call, in pieces
    P-->>H: finish_reason + usage
    P-->>H: [DONE]
    Note over H: join all pieces into one message
```

## The raw response

It is one HTTP response that stays open. Every piece is a line that starts with `data:`. This is a real one, with the extra fields left out:

```text
data: {"choices":[{"delta":{"content":"Let me"}}]}
data: {"choices":[{"delta":{"content":" read that"}}]}
data: {"choices":[{"delta":{"content":" file for"}}]}
data: {"choices":[{"delta":{"content":" you."}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_8V5Z","function":{"name":"read","arguments":""}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\": \""}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"hello.txt\""}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}]}
data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":294,"completion_tokens":119}}
data: [DONE]
```

The arguments of the tool also come in pieces: `{"path": "` then `hello.txt"` then `}`. The JSON is broken until the last piece, so **a tool can run only when the stream has ended**.

After joining, it is the same message as without streaming, and this goes into the list:

```json
{
  "role": "assistant",
  "content": "Let me read that file for you.",
  "tool_calls": [
    {
      "id": "call_8V5Z",
      "type": "function",
      "function": { "name": "read", "arguments": "{\"path\": \"hello.txt\"}" }
    }
  ]
}
```

## Showing Markdown

Models write Markdown, for example `**bold**` and lists. The raw signs are hard to read, so [markdown.go](../markdown.go) draws them in the terminal. But the text comes in pieces, and a piece can end in the middle of a sign:

```json
{ "choices": [{ "delta": { "content": "This is **bo" } }] }
```
```json
{ "choices": [{ "delta": { "content": "ld** text" } }] }
```

So `Markdown` waits until a **word** is complete, and then draws it. A word is also what it must know to start a new row at the right place. Inside a code block it waits for the whole line.

This changes only your screen. The model gets back exactly what it wrote. And if the output goes to a file, nothing is changed either.

## The code

`readStream` in [stream.go](../stream.go) does both jobs, print and join. The heart of it:

```go
text.WriteString(choice.Delta.Content) // join
onText(choice.Delta.Content)           // print

call := &message.ToolCalls[part.Index] // index: which call this piece belongs to
call.Function.Arguments += part.Function.Arguments
```

Three details that are easy to get wrong:

- **Errors look different.** A wrong key gives normal JSON, not a stream, so `Call` checks the `Content-Type` first. An error can also come in the middle, inside a piece.
- **A stream can be cut off.** If there was no `finish_reason`, the answer is not complete, and tinycode reports an error. It does not run half a tool call.
- **Reasoning must go back unchanged.** Models that think first send that text too, sometimes with a signature. `joinReasoning` puts it together exactly as it was.

Next: [Context](context.md)
