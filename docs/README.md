# How tinycode works

Each page has the same four parts: the **idea**, the **big picture**, the **raw JSON** from a real run, and the **code** that does it.

| Page | Question it answers |
|---|---|
| 1. [API calls](api-calls.md) | What is sent to the provider, and what comes back? |
| 2. [Tools](tools.md) | How can a model that only writes text change a file? |
| 3. [Streaming](streaming.md) | Why does the answer appear word by word? |
| 4. [Context](context.md) | What happens when the chat becomes too long? |
| 5. [Memory](memory.md) | How does it know something tomorrow? |
| 6. [Sub-agents](subagents.md) | How can it read 20 files and remember only the answer? |
| 7. [Claude Code compared](claude-code.md) | How does the real one do it, and what could we add? |

## The big picture

```mermaid
flowchart TD
    You <--> Chat["chat.go<br/>reads what you type"]
    Chat --> Loop["agent.go<br/>THE LOOP"]
    Loop -->|"too long?"| Context["context.go<br/>makes the list shorter"]
    Loop -->|"all messages"| Model["model.go + stream.go<br/>one API call"]
    Model <--> P["OpenRouter"]
    Loop -->|"a tool call"| Tools["tools.go<br/>search.go"]
    Tools --> Files["your files and shell"]
    Tools --> Sub["subagent.go<br/>a second loop"]
    Tools --> Memory["memory.go"]
    Memory -.->|"next chat"| Loop
    Chat --> Session["session.go<br/>saves the list"]
    Loop --> Screen["screen.go<br/>what you see"]
```

## The one idea

**The model knows only what is in `messages`.** Every feature here is a way to choose what goes into that list:

| Feature | What it does to the list |
|---|---|
| Tool | Adds a result |
| Memory, `AGENTS.md` | Adds text to the first message |
| Reading part of a file, search | Adds less |
| Clearing old results | Removes text from old messages |
| Compaction | Replaces old messages with a summary |
| Sub-agent | Uses another list, and adds only the answer to this one |
| Saved session | Writes the list to a file |

To see the list yourself, type `/show` in the chat, or start with `tinycode -show`.
