# Sub-agents

**The idea:** to answer one question, an agent may have to read ten files. If it reads them itself, all ten stay in its list and are sent again on every later step. So it gives the question to a **helper with its own empty list**. The helper reads the files and returns only the answer.

It is not a smarter model. It is the same loop, with another list.

## The big picture

```mermaid
sequenceDiagram
    participant U as You
    participant A as Main agent (list A)
    participant B as Helper (list B, empty)
    U->>A: Where is the HTTP request made?
    A->>B: tool call "agent" with a task
    Note over B: search, read, search...<br/>grows to 8,504 tokens
    B-->>A: only the final answer
    Note over B: list B is thrown away
    A->>U: In src/telegram.rs, function call
```

## The raw JSON

This real run took 6 API calls. The question was about a small Rust project.

**Request 1, list A.** The model sees 8 tools and chooses `agent`:

```json
{
  "role": "assistant",
  "content": null,
  "tool_calls": [
    {
      "id": "call_01a2",
      "type": "function",
      "function": {
        "name": "agent",
        "arguments": "{\"task\": \"Find where the code makes an HTTP request to Telegram. Report the exact file path, the function name containing the request, and the line number(s).\"}"
      }
    }
  ]
}
```

**Request 2, list B.** A new list with only 2 messages, and only 2 tools. Your question is not in it, so the task must say everything:

```json
{
  "messages": [
    { "role": "system", "content": "You help a coding agent by looking things up in a project. You can read and search files, but not change anything..." },
    { "role": "user",   "content": "Find where the code makes an HTTP request to Telegram. Report the exact file path..." }
  ],
  "tools": ["read", "search"]
}
```

(In the real request, `tools` has the full descriptions.)

**Requests 3, 4 and 5, list B.** The helper searches and reads. Its list grows.

**Request 6, list A.** Everything the helper did is now one tool result:

```json
{
  "messages": [
    { "role": "system",    "content": "You are a coding agent..." },
    { "role": "user",      "content": "Use the agent tool once: in which file and function is the HTTP request to Telegram made?" },
    { "role": "assistant", "content": null, "tool_calls": [{ "id": "call_01a2", "type": "function", "function": { "name": "agent", "arguments": "{\"task\": \"...\"}" } }] },
    { "role": "tool", "tool_call_id": "call_01a2", "content": "There is exactly one place in the codebase that performs an HTTP request to Telegram: src/telegram.rs, impl Api for Http { fn call(...) }, line 27..." }
  ]
}
```

## What it saved

| Request | List | Messages | Input tokens |
|---|---|---|---|
| 1 | A | 2 | 1,231 |
| 2 | B | 2 | 727 |
| 3 | B | 5 | 4,904 |
| 4 | B | 7 | 6,746 |
| 5 | B | 9 | 7,917 |
| 6 | **A** | **4** | **1,986** |

List A has grown by only 755 tokens. The files and search results stayed in list B.

It is **not free**: the helper's calls cost money too. For one small question it is cheaper to search directly. It helps when the main chat goes on for a long time afterwards.

## The code

`delegate` in [subagent.go](../subagent.go). Here it is, shortened:

```go
model := *a.model // a copy, because each list has its own size

sub := &Agent{
	model:    &model,
	settings: a.settings,
	tools:    readTools(), // read and search, nothing else
	approver: a.approver,
	screen:   a.screen.Inside(), // moved to the right, with a line
}
err = sub.Run(ctx, task) // the same loop

a.model.Cost = model.Cost // its cost is your cost
return sub.answer, err    // only this goes into our list
```

Three decisions:

- **It can only read.** You see its steps in short form, so it should not change files on its own.
- **It has no `agent` tool.** So a helper cannot start more helpers.
- **One at a time.** Bigger agents run many at once. That is faster, but the code is harder to follow.

Next: [Claude Code compared](claude-code.md)
