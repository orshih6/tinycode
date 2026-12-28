# Skills

**The idea:** you have instructions for many kinds of work: how to make a release, how to write a changelog, how to test the login. If all of them are in `AGENTS.md`, all of them are sent with every request, also when you only ask a small question. A skill splits them in two:

- **The description** is one sentence. The model always sees it.
- **The text** is loaded only when the model needs it.

It is like the table of contents of a book: you read it first, and then open one chapter.

## The big picture

```mermaid
sequenceDiagram
    participant U as You
    participant H as Harness
    participant M as Model
    H->>M: tools: ... skill ("changelog: How to write an entry...")
    U->>M: Add a function, and a changelog entry
    M->>H: tool call: skill "changelog"
    H->>M: the full text of SKILL.md
    Note over M: now it knows your rules
    M->>H: tool call: edit CHANGELOG.md
```

## An example

A skill is a folder with a file `SKILL.md`. This one is `.tinycode/skills/changelog/SKILL.md`:

```markdown
---
name: changelog
description: How to write an entry in CHANGELOG.md. Use it for every change that users can see.
---
Add one line at the top of CHANGELOG.md, below the title:

    - YYYY-MM-DD: what changed, in the past tense, under 10 words. (#ori)

Use today's date. Always end the line with (#ori).
```

| Folder | For |
|---|---|
| `~/.tinycode/skills/` | You, in every project |
| `.tinycode/skills/` | This project. It wins if both have the same name |

You can also start a skill yourself: type `/changelog` or `/changelog for the new login`.

The folder can have more files, for example a script. The model is told where the folder is, so the text can say "run `check.sh` from this folder".

## The raw JSON

**Every request** has the `skill` tool. Only the description of each skill is in it:

```json
{
  "type": "function",
  "function": {
    "name": "skill",
    "description": "Load the instructions of a skill. If a task fits one of these skills, load it before you start:\n- changelog: How to write an entry in CHANGELOG.md. Use it for every change that users can see.",
    "parameters": {
      "type": "object",
      "properties": { "name": { "type": "string", "description": "Name of the skill" } },
      "required": ["name"]
    }
  }
}
```

**The model asks for it.** The request was only "add the changelog entry 'Added the avg function'":

```json
{ "id": "call_585a", "type": "function", "function": { "name": "skill", "arguments": "{\"name\": \"changelog\"}" } }
```

**The text comes back** as a normal tool result:

```json
{
  "role": "tool",
  "tool_call_id": "call_585a",
  "content": "Instructions of the skill \"changelog\". Its files are in /project/.tinycode/skills/changelog.\n\nAdd one line at the top of CHANGELOG.md, below the title:\n\n    - YYYY-MM-DD: what changed..."
}
```

**And the model follows it.** Nobody had told it about the date or `(#ori)`:

```text
- 2026-12-28: Added the avg function. (#ori)
```

## The description decides everything

The model chooses by the description alone. So say **what** the skill does and **when** to use it:

| | |
|---|---|
| Bad | `Changelog helper` |
| Good | `How to write an entry in CHANGELOG.md. Use it for every change that users can see.` |

## The code

[skills.go](../skills.go). `loadSkills` reads the files at the start, and `skillTool` makes the tool. If you have no skills, the tool is not sent at all. Start tinycode again after you add a skill.

`readTextFile` reads the part between the `---` lines. It is used for [special helpers](subagents.md) too.

Next: [MCP](mcp.md)
