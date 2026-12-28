# Plan mode

**The idea:** for a bigger task, you want to know what the agent will do *before* it changes ten files. So it first reads and writes a plan. You say yes, no, or what to change. Only then can it work.

## The big picture

```mermaid
flowchart TD
    A["/plan add a login page"] --> B["The model reads the code.<br/>It cannot change anything"]
    B --> C["It writes a plan"]
    C --> Q{"You"}
    Q -->|"put it into a new file"| B
    Q -->|yes| D["Normal mode:<br/>do the plan"]
    Q -->|no| E["Nothing happens"]
```

## An example

From a real run, shortened:

```text
> /plan add a function min to main.go

1. main.go: add func min(n []int) int below avg.
2. Check: go vet . and go run .

Do this plan? yes / no / or type what to change: put it into a new file min.go

1. Create min.go with func min(n []int) int. main.go is left as it is.
2. Check: go vet . and go run .

Do this plan? yes / no / or type what to change: y

● write min.go
```

A wrong plan costs you one sentence. Wrong code in ten files costs much more.

## Two parts: a wish and a wall

**1. The prompt** asks for a plan:

```json
{ "role": "user", "content": "Make a plan for the task below. Until I say yes, you can only read... Task: add a function min to main.go" }
```

**2. The harness** refuses every tool that could change something. If the model tries, it gets this:

```json
{ "role": "tool", "tool_call_id": "call_1", "content": "\nerror: you are in plan mode: only reading is allowed until the user says yes to your plan" }
```

Why both? With only the prompt, a model sometimes starts too early. With only the wall, it does not know what you want. You see the same pair in many places: **the prompt says what we want, and the code makes sure**.

`bash` is refused too, although many commands only read. Nobody can say that for sure by looking at a command.

Not stopped: commands that were already running in the [background](background.md), and your own [hooks](hooks.md).

## The code

[plan.go](../plan.go): `planPrompt` is the wish, `planTools` and `checkPlan` are the wall, and `plan` asks you.

Next: [Background commands](background.md)
