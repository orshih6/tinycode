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

## The five parts

| Part | What it does | Where |
|---|---|---|
| **Loop** | Calls the model until it stops asking for tools | `Run` in [agent.go](agent.go) |
| **Messages** | The memory. Models remember nothing, so the whole list is sent each time | `messages` in [agent.go](agent.go) |
| **Tools** | `bash`, `read`, `write`, `edit`. The model sees only a name, a description and the arguments | [tools.go](tools.go) |
| **Model** | One HTTP request to OpenRouter | [model.go](model.go) |
| **Permission** | Asks you before anything that can change your computer | `approver` in [main.go](main.go) |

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
tinycode -show "count the go files"  # print every message: the best way to learn
tinycode -model z-ai/glm-5.4         # another model
```

In the chat, `/clear` starts again, `/exit` quits and Ctrl-C stops the current turn.

**Safety:** a command you allow runs with your full user rights; there is no sandbox. `-yolo` stops asking, so use it only in a folder or container you can lose. Files the agent reads are sent to OpenRouter and the model's provider.

## Read the code in this order

1. `Run` in [agent.go](agent.go): the loop
2. [model.go](model.go): what is sent and what comes back
3. [tools.go](tools.go): how a tool is described and run
4. [main.go](main.go): the chat and the permission question

Then add a tool of your own: one more entry in `defaultTools`.

## What bigger agents add

Claude Code, [opencode](https://github.com/anomalyco/opencode) and [pi](https://github.com/earendil-works/pi) have a loop like this one inside. Around it they add, for example, streaming, a summary of old messages when the list gets too long, saved sessions, MCP tools and sub-agents. [mini-swe-agent](https://github.com/SWE-agent/mini-swe-agent) is another small one that is good to read.

## License

MIT
