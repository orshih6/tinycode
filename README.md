# tinycode

A very small coding agent for the terminal, written to learn how an **agent harness** works.
It is Go with only the standard library, and it uses any model on [OpenRouter](https://openrouter.ai) that supports tools.

## What is a harness?

A model can only write text. It cannot open a file, run a test or remember your last message.
The **harness** is the normal program around the model that does those things for it.

```mermaid
flowchart TD
    U["You: fix the failing test"] --> M["Message list<br/>(the only memory)"]
    M -->|"send all of it, every time"| L["Model<br/>(OpenRouter)"]
    L --> Q{"Did it ask<br/>for a tool?"}
    Q -->|"no, only text"| D["Show the answer, stop"]
    Q -->|yes| A{"Do you<br/>allow it?"}
    A -->|yes| T["Run the tool"]
    A -->|no| N["Result: not allowed"]
    T --> R["Add the result to the list"]
    N --> R
    R --> M
```

That circle is the **agent loop**. It is `Run` in [agent.go](agent.go), and the rest of the code supports it.

## One real run

The test failed because a loop started at `1` instead of `0`. The middle steps are shortened here.

```mermaid
sequenceDiagram
    participant U as You
    participant H as Harness
    participant M as Model
    participant C as Your computer
    U->>H: The test fails. Fix it.
    H->>M: system + user message + tool list
    M-->>H: tool call: bash "go test ./..."
    H->>C: run it
    C-->>H: FAIL, got 5, want 6
    H->>M: all messages so far + that result
    M-->>H: tool call: edit sum.go
    H->>C: change the file
    H->>M: all messages so far + "ok"
    M-->>H: "Fixed." (no tool call)
    H->>U: Fixed.
```

**To learn how each part works, with the raw JSON, read the [docs](docs/README.md).**

## The parts

| Part | What it does | Code | Explained |
|---|---|---|---|
| **Loop** | Calls the model until it stops asking for tools | [agent.go](agent.go) | [API calls](docs/api-calls.md) |
| **Model** | One HTTP request; the answer comes in pieces | [model.go](model.go), [stream.go](stream.go) | [Streaming](docs/streaming.md) |
| **Tools** | `read`, `search`, `bash`, `write`, `edit`, `remember`, `todo`, `agent` | [tools.go](tools.go), [search.go](search.go), [undo.go](undo.go) | [Tools](docs/tools.md) |
| **Context** | Keeps the message list small | [context.go](context.go) | [Context](docs/context.md) |
| **Memory** | Facts and saved chats | [memory.go](memory.go), [session.go](session.go) | [Memory](docs/memory.md) |
| **Sub-agent** | A helper with its own message list | [subagent.go](subagent.go) | [Sub-agents](docs/subagents.md) |
| **Chat** | Commands, and the question before a tool runs | [chat.go](chat.go), [screen.go](screen.go) | |
| **Settings** | Your choices, read once at the start | [settings.go](settings.go) | below |

Three ideas that are easy to miss:

- **An error is also a result.** When a command fails, the model gets the error text and tries something else. That is why agents can fix their own mistakes.
- **Long work costs more per step**, because the list grows and all of it is sent again. Tool output is cut to 30 KB for this reason.
- **`bash` alone is nearly enough.** The other tools make file changes safer and easier for you to check.

## Try it

```sh
go install github.com/orshih6/tinycode@latest
export OPENROUTER_API_KEY=...        # https://openrouter.ai/keys

tinycode                             # chat
tinycode "explain this project"      # one task, then exit
tinycode -continue                   # go on with the last chat
tinycode -show "count the go files"  # print every API call: the best way to learn
tinycode -model z-ai/glm-5.4         # another model
```

Each kind of text has its own color, and long results are shortened:

```
> run the tests                      what you type: light blue

● bash go test -v ./...              a tool call: green dot, bold name
  ⎿ === RUN   TestSum                its result: grey
    --- PASS: TestSum (0.00s)
    PASS
    … +1 line · /expand 1
```

This changes only your screen; the model always gets the full result. When tinycode asks for permission, it shows the whole command or change.

| Command | |
|---|---|
| `/show` | Show or hide the text of every API call |
| `/expand [n]` | Show a tool call in full |
| `/undo` | Take back the last file change |
| `/todo` | Show the plan |
| `/compact` | Replace the conversation with a summary |
| `/clear` | Start a new chat |
| `/sessions`, `/resume [n]` | List the saved chats, go on with one |
| `/exit` | Quit. Ctrl-C stops only the current turn |

## Settings

Like Claude Code, tinycode reads up to two `settings.json` files. Every line is optional.

```mermaid
flowchart LR
    A["Defaults"] --> B["~/.tinycode/settings.json<br/>(you, every project)"]
    B --> C[".tinycode/settings.json<br/>(this project)"]
    C --> D["-model flag"]
    D --> E["Used by the loop"]
```

Each step wins over the one before it. `allow` and `deny` lists are added together.

```json
{
  "model": "deepseek/deepseek-v4.1-flash-1214",
  "maxSteps": 50,
  "clearAt": 50000,
  "compactAt": 100000,
  "apiKeyHelper": "security find-generic-password -s openrouter -w",
  "permissions": {
    "allow": ["bash(go test ./...)", "bash(git status)"],
    "deny": ["write"]
  }
}
```

- **`maxCost`** stops the loop when the chat has cost that many dollars, for example `0.5`. The last call can go a little over it. No limit if you leave it out.
- **`clearAt`** and **`compactAt`** are sizes in tokens; see [Context](docs/context.md).
- **`apiKeyHelper`** is a command that prints your key, so the key is not in this file. `OPENROUTER_API_KEY` wins if it is set.
- **`allow`** runs without asking, **`deny`** never runs, and everything else asks you. `deny` wins, even over `-yolo`.
- A rule is a tool name (`edit`) or one exact command (`bash(go test ./...)`). Denying one command is not real protection, because the model can write it another way; deny `bash` itself for that.
- `allow` and `apiKeyHelper` work only in your own file. If not, a project you download could run commands on your computer.

For instructions in plain words, put an `AGENTS.md` or `CLAUDE.md` in the project. It is added to the system prompt. Instructions for all your projects go in `~/.tinycode/AGENTS.md`.

**Safety:** a command you allow runs with your full user rights; there is no sandbox. `-yolo` stops asking, so use it only in a folder or container you can lose. Files the agent reads are sent to OpenRouter and the model's provider.

## Read the code in this order

1. `Run` in [agent.go](agent.go): the loop
2. [model.go](model.go) and [stream.go](stream.go): what is sent and what comes back
3. [tools.go](tools.go): how a tool is described and run
4. [context.go](context.go): what happens when the list is too long
5. [subagent.go](subagent.go): the same loop again, with another list
6. [memory.go](memory.go) and [session.go](session.go): what is saved
7. [main.go](main.go), [chat.go](chat.go) and [screen.go](screen.go): the program around it

Then add a tool of your own: one more entry in `allTools`.

## What bigger agents add

[opencode](https://github.com/anomalyco/opencode) and [pi](https://github.com/earendil-works/pi) have a loop like this one inside. [Claude Code compared](docs/claude-code.md) lists what is still missing here. [mini-swe-agent](https://github.com/SWE-agent/mini-swe-agent) is another small one that is good to read.

## License

MIT
