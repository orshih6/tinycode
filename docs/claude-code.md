# Claude Code compared

How does [Claude Code](https://code.claude.com/docs) do the same things? This page is from its public documentation (December 2026). The ideas are the same; Claude Code has more of everything.

## Memory

| | tinycode | Claude Code |
|---|---|---|
| Your instructions, every project | `~/.tinycode/AGENTS.md` | `~/.claude/CLAUDE.md` |
| Project instructions | `AGENTS.md` or `CLAUDE.md` | `CLAUDE.md`, or `AGENTS.md` |
| Rules for some files only | no | `.claude/rules/`, loaded when a matching file is read |
| Facts the model saves | `.tinycode/memory.md`, when you ask | "Auto memory": it decides itself. `MEMORY.md` is loaded up to 200 lines or 25 KB |

[Its documentation](https://code.claude.com/docs/en/memory) says the same as our [Memory](memory.md) page: every session starts with an empty context, and these files carry the knowledge over.

## Settings

| | tinycode | Claude Code |
|---|---|---|
| You, every project | `~/.tinycode/settings.json` | `~/.claude/settings.json` |
| The project, shared | `.tinycode/settings.json` | `.claude/settings.json` |
| You, in this project only | `.tinycode/settings.local.json` | `.claude/settings.local.json` |
| Your company | no | managed settings |
| Permission rules | `allow`, `deny` | `allow`, `ask`, `deny` |

## Context

| | tinycode | Claude Code |
|---|---|---|
| Compaction | Summary + newest messages | A structured summary |
| After compaction | Instructions and memory are read again | The same |
| [Sub-agents](subagents.md) | One that only reads, and your own | Several kinds, and your own. "Explore" cannot edit files either |
| Undo | `/undo` for one change, `/rewind` for files and chat | `/rewind` (also `/undo`), to any earlier prompt, files and chat |

## Extending it

| | tinycode | Claude Code |
|---|---|---|
| [Hooks](hooks.md) | Before and after a tool, and when the agent wants to stop | Many more moments, for example when a session starts |
| [Skills](skills.md) | `.tinycode/skills/NAME/SKILL.md` | `.claude/skills/NAME/SKILL.md`, with more options |
| [MCP](mcp.md) | Tools, from programs on your computer | Also servers on the web, and more than tools |
| [Sandbox](sandbox.md) | Network on or off | A list of allowed websites |
| Project you do not know | Shows what it wants to run, asks once | Asks if you trust the folder |
| [MCP tools](mcp.md) only when needed | When the descriptions are long | Yes, it searches for them |
| [Plan mode](plan.md) | `/plan` | Yes, with a key or `/plan` |
| [Background commands](background.md) | The model is told at its next call | It is also woken up when a command ends |
| [Images](web-and-images.md) | From files | Also pasted |

## What is still missing

Not much that would teach you something new. Good exercises for your own changes:

1. **Wake the model up when a background command ends**, also while the program waits for you to type.
2. **Mark the cache for Qwen models**, which need the mark inside a message.
3. **Ask rules**: a list `ask` next to `allow` and `deny`, for tools that must ask even with `-yolo`.

Themes, plugins and editor extensions are left out on purpose. They are a lot of code, and they teach little about agents.
