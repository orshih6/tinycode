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
| 7. [Hooks](hooks.md) | How do I make a rule that the model cannot forget? |
| 8. [Skills](skills.md) | How can it know 50 procedures without reading them all? |
| 9. [MCP](mcp.md) | How does it get tools from other programs? |
| 10. [Sandbox and trust](sandbox.md) | What can go wrong, and what stops it? |
| 11. [Plan mode](plan.md) | How do I see the plan before anything changes? |
| 12. [Background commands](background.md) | How can it work while a server runs? |
| 13. [Web pages and images](web-and-images.md) | How can a page or a picture go into a list of text? |
| 14. [Typing](typing.md) | How can a list appear before I press Enter? |
| 15. [Claude Code compared](claude-code.md) | How does the real one do it, and what is missing here? |

## The big picture

```mermaid
flowchart TD
    You <--> Chat["chat.go<br/>reads what you type"]
    Chat --> Loop["agent.go<br/>THE LOOP"]
    Loop -->|"too long?"| Context["context.go<br/>makes the list shorter"]
    Loop -->|"all messages"| Model["model.go + stream.go<br/>one API call"]
    Model <--> P["OpenRouter"]
    Loop -->|"a tool call"| Tools["tools.go<br/>search.go"]
    Tools --> Sandbox["sandbox.go<br/>a wall"] --> Files["your files and shell"]
    Tools --> Sub["subagent.go<br/>a second loop"]
    Tools --> Memory["memory.go"]
    Tools --> Skills["skills.go"]
    Tools --> MCP["mcp.go<br/>other programs"]
    Loop -->|"before and after a tool,<br/>and at the end"| Hooks["hooks.go<br/>your commands"]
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
| Skill | Adds instructions, only when they are needed |
| MCP | Adds tools (next to the list, but sent and paid for with it) |
| `fetch`, `websearch`, `look`, `@file` | Adds a page, search results, a picture or a file |
| Background command | Adds a message when it has ended |
| Plan mode | Adds an error if the model tries to change something |
| Hook | Adds an error or a warning to a result, or sends the model back to work |
| Rewind | Cuts the end off |
| Saved session | Writes the list to a file |

To see the list yourself, type `/show` in the chat, or start with `tinycode -show`.
