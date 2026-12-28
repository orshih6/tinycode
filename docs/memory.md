# Memory

**The idea:** the model remembers nothing, not even your last message. All "memory" is text that the harness saves and sends again.

## The big picture

There are four kinds. They differ in who writes them and how long they live:

| Kind | Who writes it | Lives until | Where |
|---|---|---|---|
| The message list | Everybody | The chat ends | In the program |
| Saved session | tinycode | You delete the file | `~/.tinycode/sessions/` |
| Facts | The model, when you ask | You delete the line | `.tinycode/memory.md` |
| Instructions | You | You change the file | `AGENTS.md` or `CLAUDE.md`, and `~/.tinycode/AGENTS.md` |

```mermaid
flowchart LR
    R["Rules in the code"] --> S["System message"]
    G["~/.tinycode/AGENTS.md<br/>you, every project"] --> S
    P["AGENTS.md or CLAUDE.md<br/>this project"] --> S
    F[".tinycode/memory.md<br/>facts"] --> S
    S --> L["Message list"]
    V["Saved session"] -->|"/resume"| L
    L --> M["Model"]
```

---

## Facts

**Step 1.** You say *"Remember that I like short answers."* The model calls a tool:

```json
{
  "role": "assistant",
  "content": null,
  "tool_calls": [
    {
      "id": "call-5680",
      "type": "function",
      "function": { "name": "remember", "arguments": "{\"fact\": \"User prefers short answers.\"}" }
    }
  ]
}
```

**Step 2.** tinycode adds one line to `.tinycode/memory.md`. No API call:

```markdown
- User prefers short answers.
```

**Step 3.** Tomorrow you start a new chat. The list is empty, but the fact is now **in the system message**:

```json
{
  "messages": [
    { "role": "system", "content": "You are a coding agent...\n\nFacts you saved in earlier chats:\n\n- User prefers short answers." },
    { "role": "user",   "content": "What do you know about me?" }
  ]
}
```

The model answers: *"Only one thing saved: you prefer short answers."*

That is all. It looks like learning, but it is one line in a text file. You can read, change or delete it.

A new fact is not put into the system message of the *current* chat. The model already saw it there, and changing the first message would lose the [cache](context.md#the-cache-why-not-clean-up-on-every-step).

**What we learned:** at first the model also saved things you only mentioned. The fix was one sentence in the description of the tool: *"Use it only when the user says to remember something."*

---

## Saved sessions

After every turn tinycode writes the whole list to a file:

```json
{
  "dir": "/project",
  "title": "Keep a todo list. 1) find and fix the bug in sum.go, 2) add …",
  "saved": "2026-12-28T12:05:12+08:00",
  "context": 2365,
  "request": "Keep a todo list. 1) find and fix the bug in sum.go...",
  "todo": "[x] find and fix the bug in sum.go\n[x] add Max with a test",
  "messages": ["... the message list ..."]
}
```

To go on, tinycode reads the file and puts `messages` back. The model cannot tell the difference: it sees the same list as before.

- `tinycode -continue` goes on with the last chat of this folder.
- `/sessions` lists them, and `/resume 2` opens the second one.

These files hold everything the agent has read, so they are in your home folder, not in the project, and only you can read them. Delete them when you want.

---

## The code

| What | Function | File |
|---|---|---|
| Build the system message | `buildSystemPrompt` | [main.go](../main.go) |
| Save a fact, read the facts | `remember`, `memory` | [memory.go](../memory.go) |
| Save a chat, list them, go on | `save`, `sessions`, `resume` | [session.go](../session.go) |

`buildSystemPrompt` only joins texts. The most general comes first and the most exact comes last:

```go
prompt := rules + yourInstructions + projectInstructions + facts // shortened
```

Next: [Sub-agents](subagents.md)
