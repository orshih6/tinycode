# What is sent to the provider

You ask one question: **"How many .go files are here?"**
This takes **2 API calls**. The JSON is from a real run; long texts and extra fields are left out.

```mermaid
sequenceDiagram
    participant L as Your laptop (tinycode)
    participant P as Provider (OpenRouter)
    L->>P: Request 1: the question + the tools
    P-->>L: Response 1: please run "ls *.go | wc -l"
    Note over L: runs the command, gets 2
    L->>P: Request 2: everything again + the result 2
    P-->>L: Response 2: There are 2 .go files here.
```

Every request goes to the same address:

```http
POST https://openrouter.ai/api/v1/chat/completions
Authorization: Bearer <your key>
Content-Type: application/json
```

---

## Step 1 · Request 1: laptop ➜ provider

```json
{
  "model": "deepseek/deepseek-v4.1-flash-1214",
  "stream": true,
  "messages": [
    {
      "role": "system",
      "content": "You are a coding agent working in the user's terminal..."
    },
    {
      "role": "user",
      "content": "How many .go files are here?"
    }
  ],
  "tools": [
    {
      "type": "function",
      "function": {
        "name": "bash",
        "description": "Run a shell command in the working directory...",
        "parameters": {
          "type": "object",
          "properties": {
            "command": { "type": "string", "description": "The command to run" }
          },
          "required": ["command"]
        }
      }
    }
  ]
}
```

- `messages`: the conversation so far.
- `tools`: what the model may ask for. The other tools are sent in the same way; see [Tools](tools.md).
- `stream`: send the answer in small pieces while it is being written. The responses below are shown after the pieces are joined; see [Streaming](streaming.md).

## Step 2 · Response 1: provider ➜ laptop

```json
{
  "choices": [
    {
      "finish_reason": "tool_calls",
      "message": {
        "role": "assistant",
        "content": null,
        "tool_calls": [
          {
            "id": "call_63f9",
            "type": "function",
            "function": {
              "name": "bash",
              "arguments": "{\"command\": \"ls *.go | wc -l\"}"
            }
          }
        ]
      }
    }
  ]
}
```

- `finish_reason` is `tool_calls`: **not done yet**, the model wants a tool.
- `content` is `null`: there is no answer yet.
- The model did **not** run anything. It only wrote this text.

## Step 3 · Your laptop runs the command

```console
$ ls *.go | wc -l
2
```

No API call here. The provider does not see this step.

## Step 4 · Request 2: laptop ➜ provider

The first two messages are the same as before. The last two are **new**.

```json
{
  "model": "deepseek/deepseek-v4.1-flash-1214",
  "stream": true,
  "messages": [
    {
      "role": "system",
      "content": "You are a coding agent working in the user's terminal..."
    },
    {
      "role": "user",
      "content": "How many .go files are here?"
    },
    {
      "role": "assistant",
      "content": null,
      "tool_calls": [
        {
          "id": "call_63f9",
          "type": "function",
          "function": {
            "name": "bash",
            "arguments": "{\"command\": \"ls *.go | wc -l\"}"
          }
        }
      ]
    },
    {
      "role": "tool",
      "tool_call_id": "call_63f9",
      "content": "2"
    }
  ],
  "tools": ["... the same tools again ..."]
}
```

- The `assistant` message is the model's own request, sent back to it, because it remembers nothing.
- The `tool` message is the result. Its `tool_call_id` matches the `id` of the request.

## Step 5 · Response 2: provider ➜ laptop

```json
{
  "choices": [
    {
      "finish_reason": "stop",
      "message": {
        "role": "assistant",
        "content": "There are 2 .go files here."
      }
    }
  ]
}
```

- `finish_reason` is `stop` and there are no `tool_calls`: **done**. The loop ends.

---

## How does the program know what to do next?

| The response has | Meaning | tinycode does |
|---|---|---|
| `tool_calls` | "Run this for me" | Runs it, adds the result, calls the API again |
| no `tool_calls`, `finish_reason: "stop"` | "I am done" | Shows the answer and ends the loop |

To see this for your own question, run `tinycode -show "your question"`.

## Where it is in the code

| Step | Function | File |
|---|---|---|
| The loop: call, run tools, call again | `Run` | [agent.go](../agent.go) |
| Build the request and send it | `Call` | [model.go](../model.go) |
| Describe the tools as JSON | `toolSchemas` | [model.go](../model.go) |
| Join the pieces of the response | `readStream` | [stream.go](../stream.go) |
| Run one tool | `runTool` | [agent.go](../agent.go) |

This is the loop with everything else taken out:

```go
for step := 0; step < a.settings.MaxSteps; step++ {
	reply, err := a.model.Call(ctx, a.messages, a.tools, a.screen.Text)
	a.messages = append(a.messages, reply.Raw)

	if len(reply.ToolCalls) == 0 {
		return nil // done
	}
	for _, call := range reply.ToolCalls {
		output := a.runTool(ctx, call.Function.Name, call.Function.Arguments)
		a.add(Message{Role: "tool", ToolCallID: call.ID, Content: output})
	}
}
```

## When a call fails

Providers are often busy for a few seconds. One such moment should not stop a task of 40 steps. So [retry.go](../retry.go) tries again, after 2, 5 and 15 seconds:

```text
  [OpenRouter: 429 Too Many Requests: slow down; trying again in 2s]
```

| Problem | Try again? |
|---|---|
| Too many requests (429), the server has a problem (5xx), the connection broke | Yes |
| Wrong key (401), no money (402), bad request (400) | No: it would fail again |
| The answer broke in the middle, and you have seen a part of it | No: you would see that part twice |

Why wait longer each time? If the server has too much work, thousands of programs that try again at once make it worse.

## Another model in the same chat

`/model haiku-5` changes the model, and the chat goes on. This is possible because **the chat is in our list, not in the model**. The new model gets the same messages and continues, as if it had written them.

Two things must go: the old model's saved reasoning (only that model can read it), and [images](web-and-images.md) if the new one cannot see. And the new model has nothing in its cache, so the next request costs the full price. The code is in [models.go](../models.go).

Next: [Tools](tools.md)
