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
model := *a.model // a copy, because each list has its own size; the cost counter stays shared

sub := &Agent{
	parent:   a, // so that you can undo its changes
	model:    &model,
	settings: a.settings,
	approver: a.approver,
	screen:   screenOf(ctx, a.screen).Inside(), // moved to the right, with a line
}
sub.tools, err = helper.pick(sub, a.mcp) // normally only read and search

err = sub.Run(ctx, task) // the same loop
return sub.answer, err   // only this goes into our list
```

Three decisions:

- **It can only read.** You see its steps in short form, so it should not change files on its own.
- **It has no `agent` tool.** So a helper cannot start more helpers.
- **You can undo its changes.** If a special helper (below) changes files, `/undo` and `/rewind` know about them.

## Your own helpers

The normal helper only looks things up. You can write special ones: a text file with a prompt, a list of tools and, if you like, another model. This is `.tinycode/agents/reviewer.md`:

```markdown
---
description: Reviews Go code for bugs. Give it the file names.
tools: read, search, bash
model: z-ai/glm-5.4
---
You review Go code. Read the files, look only for real bugs, and run "go vet" on them.
Reply with a list: file, line, problem. If there are none, say "no bugs found".
```

The text below the second `---` is its system prompt. Everything else is optional except the `description`: the main model needs it to choose. Your helpers for all projects go in `~/.tinycode/agents/`.

Why is this useful?

- **A fresh look.** The reviewer has not seen how the code was written, so it does not believe that it is right.
- **Fewer tools, fewer mistakes.** A helper without `write` cannot change a file.
- **Another price.** A cheap model can search, and an expensive one can think.

Its tools still ask you, as always.

## At the same time

The model can ask for several tools in one reply. If they are helpers, tinycode runs up to 4 of them at the same time. From a real run:

```json
{
  "role": "assistant",
  "content": null,
  "tool_calls": [
    { "id": "call_0JtX", "type": "function", "function": { "name": "agent", "arguments": "{\"helper\": \"reviewer\", \"task\": \"Review main.go...\"}" } },
    { "id": "call_Wo0Z", "type": "function", "function": { "name": "agent", "arguments": "{\"task\": \"Read CHANGELOG.md...\"}" } },
    { "id": "call_FBsn", "type": "function", "function": { "name": "agent", "arguments": "{\"task\": \"Read go.mod...\"}" } }
  ]
}
```

On the screen each line starts with the number of its helper, because their lines are mixed:

```text
3   │ ● read go.mod
1   │ ● read main.go
2   │ ● read CHANGELOG.md
3   └ `go.mod` in the working directory declares Go version 1.27
1   │ ● bash go vet ./...
```

All answers go back together, in the order of the calls. It does not matter who was first.

**Why only helpers, and not every tool?** Two `bash` commands could depend on each other: first write a file, then run it. Helpers have separate lists, and most of them only read.

### What makes it hard

The loop is easy: start each call with `group.Go` and wait. The things they **share** are the work:

| Shared | The problem | The solution |
|---|---|---|
| The screen | Lines of two helpers are mixed in the middle | A lock for each block of lines |
| The question "allow?" | You could answer for the wrong helper | Nobody else prints until you have answered |
| The cost | Two helpers add to it at the same time | One `Meter` with a lock, also used by `maxCost` |
| A file | Two helpers change it at the same time | One change at a time |

The code is `runTools` in [agent.go](../agent.go).

Next: [Hooks](hooks.md)
