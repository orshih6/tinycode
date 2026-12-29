# Tools

**The idea:** the model can only write text. A tool is an agreement: if the model writes a special piece of JSON, the harness does something and sends the result back.

## The big picture

```mermaid
flowchart TD
    A["Model: tool call<br/>name + arguments"] --> B["1. Find the tool"]
    B --> C["2. Check the arguments"]
    C --> D{"3. Forbidden by deny, plan mode,<br/>the sandbox or a hook?"}
    D -->|yes| X["error"]
    D -->|no| E{"4. Is it safe, or<br/>already allowed?"}
    E -->|yes| G["5. Run it"]
    E -->|no| F{"Ask you"}
    F -->|yes| G
    F -->|no| X
    G --> H["Result goes into the list"]
    X --> H
```

Every way ends in the same place: **the model always gets a result, also when it is an error**. It reads the error and tries something else.

## The tools

| Tool | What it does | Asks you? |
|---|---|---|
| `read` | Reads a file, or a part of it | Only outside the project |
| `search` | Finds text in files | Only outside the project |
| `bash` | Runs a command, also in the [background](background.md) | Yes |
| `job` | Shows or stops a command in the background | No |
| `fetch` | Reads a [web page](web-and-images.md) | Yes |
| `websearch` | [Searches the web](web-and-images.md) | Yes |
| `look` | Looks at an [image](web-and-images.md) | Only outside the project |
| `write`, `edit` | Create or change a file | Yes |
| `remember` | Saves a fact, see [Memory](memory.md) | Yes |
| `todo` | Writes down a plan | No |
| `agent` | Starts a helper, see [Sub-agents](subagents.md) | No, but its tools do |
| `skill` | Loads instructions, see [Skills](skills.md) | No |
| `mcp__...` | Tools from other programs, see [MCP](mcp.md) | Yes |

## The raw JSON

The model sees this for `read`. It is sent with every request:

```json
{
  "type": "function",
  "function": {
    "name": "read",
    "description": "Read a text file. Returns the first 500 lines; for a longer file, use start and lines to read only the part you need.",
    "parameters": {
      "type": "object",
      "properties": {
        "path":  { "type": "string",  "description": "Path of the file" },
        "start": { "type": "integer", "description": "First line to read, counted from 1" },
        "lines": { "type": "integer", "description": "How many lines to read" }
      },
      "required": ["path"]
    }
  }
}
```

The description is the only thing that tells the model *when* to use a tool. Changing one sentence there can change how the agent behaves.

## Four small tools, and why they exist

### Read a part, and search

Both keep the list short. Reading a file of 2000 lines to find one function is expensive, because those lines are sent again on every later step. With `search` the model gets only the lines that match:

```json
{ "role": "tool", "tool_call_id": "call_2", "content": "src/telegram.rs:27: match ureq::post(&format!(\"{}/{method}\", self.base))\n" }
```

Then it reads only the part it needs. The last line tells it that there is more:

```text
[lines 60-180 of 420]
```

### Todo

In a long task a model can forget a step. So it writes a plan and updates it:

```json
{
  "name": "todo",
  "arguments": "{\"list\":\"[x] find and fix the bug in sum.go\\n[x] add Max with a test\\n[x] add Min with a test\\n[>] run the tests\"}"
}
```

The tool does almost nothing: it saves the text and answers `ok`. It works because the plan is now **near the end of the list**, where the model sees it well. The plan is also kept when the list is [compacted](context.md).

### Undo

`/undo` is not a tool, it is for you. Before `write` or `edit` changes a file, tinycode keeps the old content. `/undo` puts it back, and also adds a message:

```json
{ "role": "user", "content": "I undid your last change to /project/hello.txt. The file is as it was before that change." }
```

Without this message the model would still believe that its change is there. If the file has changed again since then, undo refuses, so your newer work is safe. Changes made by `bash` cannot be undone; use git for those.

### Rewind

`/undo` takes back one file change. `/rewind` goes back to **before one of your requests**, with the files *and* the chat:

```text
> /rewind
 2  Create a file a.txt with the text one
 1  Create b.txt with the text two, and change a.txt to three
> /rewind 1
  back to before: Create b.txt with the text two, and change a.txt to three
```

What does the model get to see?

| | The message list |
|---|---|
| `/undo` | Gets one more message: "I undid your last change" |
| `/rewind` | Becomes shorter. The later messages are gone |

After `/rewind` nobody has to tell the model anything. It knows only the list, so for the model the later part **never happened**. In the real run above we asked "What files did I ask you to create so far?", and it answered: "Only one: `a.txt`".

This is also the best way to correct an agent that went the wrong way. If you write "no, not like that", the wrong try stays in the list and the model keeps reading it. Go back and ask better.

It works because the list is only added to: a checkpoint is just "the list was this long, and there were so many file changes". If you have changed one of the files yourself, rewind refuses and changes nothing.

## The code

A tool is one entry in a list, in [tools.go](../tools.go):

```go
Tool{
	Name:          "bash",
	Description:   "Run a shell command in the working directory...", // for the model
	Params:        []Param{{Name: "command", Description: "The command to run"}},
	NeedsApproval: always,
	Run:           func(ctx context.Context, args Args) (string, error) { return runBash(ctx, args["command"]) },
	Title:         func(args Args) string { return args["command"] }, // for your screen
}
```

| Step | Function | File |
|---|---|---|
| Turn the list into JSON | `toolSchemas` | [model.go](../model.go) |
| Steps 1 to 5 above | `tryTool` | [agent.go](../agent.go) |
| Check the arguments | `parse` | [tools.go](../tools.go) |
| Rules in `settings.json` | `allows`, `denies` | [settings.go](../settings.go) |
| Ask you | `Approver.ask` | [chat.go](../chat.go) |
| Cut an output that is too long | `truncate` | [tools.go](../tools.go) |
| Keep the old file | `change`, `undo` | [undo.go](../undo.go) |
| Go back to a request | `checkpoint`, `rewind` | [rewind.go](../rewind.go) |

**Try it:** add a tool of your own, for example `time`, that returns the current time. It is one more entry in `allTools`.

Next: [Streaming](streaming.md)
