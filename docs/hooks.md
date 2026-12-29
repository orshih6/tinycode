# Hooks

**The idea:** you can write "always run `gofmt`" in `AGENTS.md`, but a model can forget it. A hook is **your own command that the harness runs before or after a tool, or when the model says it has finished**. The model cannot forget it, because the model does not decide.

> An instruction is a wish. A hook is a rule.

## The big picture

```mermaid
flowchart LR
    M["Model:<br/>edit .env"] --> B{"before hook"}
    B -->|"exit 0"| T["Run the tool"]
    B -->|"exit 1 + text"| X["The tool does not run.<br/>The model gets the text"]
    T --> A{"after hook"}
    A -->|"exit 0"| R["Normal result"]
    A -->|"exit 1 + text"| P["Result + the text"]
```

## An example

In `settings.json`:

```json
{
  "hooks": {
    "before": [
      {
        "tools": ["write", "edit"],
        "command": "case \"$TOOL_PATH\" in *.env) echo 'Never change .env files.'; exit 1;; esac"
      }
    ],
    "after": [
      {
        "tools": ["write", "edit"],
        "command": "case \"$TOOL_PATH\" in *.go) gofmt -w \"$TOOL_PATH\";; esac"
      }
    ]
  }
}
```

The first hook protects `.env` files. The second formats every Go file after a change. Leave `tools` out to run a hook for every tool.

Your command gets:

- **`$TOOL_PATH`**: the full path of the file, if the tool has one. A link is already followed. MCP tools have no `$TOOL_PATH`; look at stdin for those
- **stdin**: the whole call as JSON

```json
{ "tool": "edit", "arguments": { "path": ".env", "old": "A=1", "new": "A=1\nB=2" }, "result": "" }
```

In an after hook, `result` has what the tool returned.

## Stop hooks: do not trust "done"

The loop ends when the model asks for no more tools. But that only means that the model *thinks* it has finished. A **stop hook** checks it:

```mermaid
flowchart LR
    D["Model: Done!"] --> S{"stop hook:<br/>go test ./..."}
    S -->|"exit 0"| E["The turn ends"]
    S -->|"exit 1 + text"| L["The text goes into the list"] --> W["The model works again"] --> D
```

```json
{
  "hooks": {
    "stop": [{ "tools": ["write", "edit"], "command": "go test ./... 2>&1" }]
  }
}
```

Here `tools` means: run it only if one of these tools was used for this request, also by a helper. So a simple question does not start your tests. Add `bash` to the list if commands change your files too. Without `tools`, it runs after every answer.

From a real run. The user wanted only a better comment above `Sum`, and the model said that it was done. But the function had an old bug, so the test failed. The model gets this, and the loop goes round again:

```json
{ "role": "user", "content": "You are not finished: a hook found a problem: --- FAIL: TestSum (0.00s)\n    sum_test.go:7: got 5, want 6\nFAIL\nFAIL\tdemo\t0.618s\nFAIL" }
```

It then fixed the bug too: `the loop now starts at i := 0`. This also shows the other side: the hook wins over what you asked for. If your tests already fail before the work starts, the model will try to fix them.

- **At most 3 times** for one request. Then tinycode stops with an error. Without this limit, a test that nobody can fix would cost money until `maxSteps`.
- **Not in plan mode**, because nothing has changed yet.
- **At most 2 minutes**, like every hook. For slow tests, run only a part of them.
- On stdin, `result` has the model's last answer.

The model can still cheat, for example by deleting the test. A hook checks only what you wrote in it.

## The raw JSON

From a real run. The model wants to change `.env`:

```json
{
  "role": "assistant",
  "content": null,
  "tool_calls": [
    {
      "id": "call_1585",
      "type": "function",
      "function": { "name": "edit", "arguments": "{\"new\": \"A=1\\nB=2\", \"old\": \"A=1\", \"path\": \".env\"}" }
    }
  ]
}
```

The hook says no. For the model this is a normal error, so it can react to it:

```json
{ "role": "tool", "tool_call_id": "call_1585", "content": "\nerror: a hook stopped this: Never change .env files." }
```

And it does. Its final answer was:

```text
.env: The edit was blocked by a hook that says "Never change .env files." I did not try again
```

So write the text for the model: say what is wrong **and what to do instead**.

## Good uses

| Hook | For example |
|---|---|
| After `write`, `edit` | Format the file, or run a linter and `exit 1` with its errors. The model then fixes them |
| Before `write`, `edit` | Protect some files |
| Before `bash` | Read the command from stdin and refuse some of them |
| After every tool | Write a log |
| Stop | Run the tests, or the build |

A before hook for `write` and `edit` does not cover `bash`: the model could still run `echo B=2 >> .env`. And on a Mac, `.ENV` is the same file as `.env`, but `*.env` does not fit it. So a hook is good against mistakes, not against somebody who tries. The [sandbox](sandbox.md) is stronger, but it does not know your own rules.

## The code

`beforeHooks`, `afterHooks` and `stopHooks` in [hooks.go](../hooks.go). The first two are called in `tryTool` in [agent.go](../agent.go), just around the line that runs the tool. The third is called in `Run`, where the loop would end.

One detail: when `gofmt` changes a file after the model did, `/undo` must know about it. If not, it would think that *you* changed the file, and refuse. That is `changedByHook` in [undo.go](../undo.go).

Next: [Skills](skills.md)
