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
| You, in this project only | no | `.claude/settings.local.json` |
| Your company | no | managed settings |
| Permission rules | `allow`, `deny` | `allow`, `ask`, `deny` |

## Context

| | tinycode | Claude Code |
|---|---|---|
| Compaction | Summary + newest messages | A structured summary |
| After compaction | Instructions and memory are read again | The same |
| Sub-agents | One kind, can only read | Several kinds, and you can write your own. "Explore" cannot edit files either |
| Undo | `/undo`, one change at a time | `/rewind` (also `/undo`), to any earlier prompt, files and chat |

## What we could add next

From most useful for learning to least:

1. **Undo to an earlier prompt**, for files *and* messages, as `/rewind` does.
2. **`.tinycode/settings.local.json`**: your own settings for one project.
3. **Your own sub-agents**: a text file with a name, a prompt and a list of tools.
4. **Skills**: instructions that are loaded only when they are needed. Only a short description is always in the context.
5. **Hooks**: your own command that runs before or after a tool.
6. **MCP**: tools that come from another program.
7. **Sub-agents at the same time.**
8. **A sandbox** for commands.
