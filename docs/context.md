# Context

**The idea:** the context is everything the model sees: the message list. All of it is sent again on every call. Keeping it small and useful is called *context engineering*, and it matters for three reasons:

- **Cost:** a longer list costs more, on every step.
- **Limit:** every model has a maximum size.
- **Quality:** old, useless text makes it harder to find what matters.

tinycode shows the size after every answer:

```text
context 11298 tokens, 9638 from cache · $0.0032 so far
```

## The big picture

There are four ways to keep the list small, from cheap to expensive:

```mermaid
flowchart TD
    A["1. Put less in<br/>search, read a part, cut long output"] --> B["2. Use another list<br/>sub-agent"]
    B --> C{"more than clearAt?<br/>50,000 tokens"}
    C -->|yes| D["3. Clear old tool results<br/>no API call"]
    D --> E{"still more than compactAt?<br/>100,000 tokens"}
    E -->|yes| F["4. Compact: write a summary<br/>one API call, details are lost"]
```

Steps 3 and 4 are `shrink` in [context.go](../context.go). It runs before every API call. You can change both limits in `settings.json`.

---

## 1. Put less in

Tool results are the biggest part of the list, so this helps most. `read` returns at most 500 lines, `search` at most 100 matches, and every output is cut to 30 KB. The cut is in the **middle**, because errors are often at the end.

## 2. Use another list

See [Sub-agents](subagents.md).

## 3. Clear old tool results

A file that was read 20 steps ago is often not needed any more. In this real run the model read 8 files, one per step, with `clearAt` set to 9000.

**Request 7**, before: 14 messages, 11,160 tokens.

```json
[
  { "role": "system",    "content": "You are a coding agent..." },
  { "role": "user",      "content": "Read file1.txt to file8.txt, one call per step. Then say DONE." },
  { "role": "assistant", "content": null, "tool_calls": [{ "id": "call_1", "type": "function", "function": { "name": "read", "arguments": "{\"path\": \"file1.txt\"}" } }] },
  { "role": "tool", "tool_call_id": "call_1", "content": "package main\n\nimport (\n... 6000 more characters ..." }
]
```

**Request 8**, after: 16 messages, but only 9,638 tokens.

```json
[
  { "role": "system",    "content": "You are a coding agent..." },
  { "role": "user",      "content": "Read file1.txt to file8.txt, one call per step. Then say DONE." },
  { "role": "assistant", "content": null, "tool_calls": [{ "id": "call_1", "type": "function", "function": { "name": "read", "arguments": "{\"path\": \"file1.txt\"}" } }] },
  { "role": "tool", "tool_call_id": "call_1", "content": "[old result removed to save space; run the tool again if you need it]" }
]
```

(Only the first 4 messages are shown.) The **call stays, only the result is gone**. So the model still knows that it read `file1.txt`, and can read it again.

The code is `clearOldResults`:

- The newest 5 results are never touched.
- It does nothing if it would save too little, because of the cache (see below).

## 4. Compact: replace old messages with a summary

If the list is still too long, tinycode asks the model for a summary. This is a normal API call; only the last message is new, and tinycode writes it, not you:

```json
{ "role": "user", "content": "Stop and write a summary of this conversation. It will replace all the messages above, so include everything needed to go on:\n- what the user asked for...\n- what is done...\n- what did not work\n- what is left to do" }
```

Then it builds a new list. This is from a real run, with the summary shortened:

```json
[
  { "role": "system", "content": "You are a coding agent..." },
  { "role": "user",   "content": "My latest request was:\n\nKeep a todo list. 1) find and fix the bug in sum.go, 2) add Max with a test, 3) add Min with a test, 4) run the tests.\n\nYou have already worked on it. The earlier messages were replaced by this summary:\n\nBug fixed in sum.go: the loop started at 1, now at 0. Max and Min added, with tests. Left to do: run go test.\n\nYour todo list:\n\n[x] find and fix the bug in sum.go\n[x] add Max with a test\n[x] add Min with a test\n[>] run the tests\n\nTrust the summary: do not repeat or check again what it says is done." },
  { "role": "assistant", "content": null, "tool_calls": [{ "id": "call_9", "type": "function", "function": { "name": "bash", "arguments": "{\"command\":\"go test -v ./...\"}" } }] },
  { "role": "tool", "tool_call_id": "call_9", "content": "--- PASS: TestSum\n--- PASS: TestMax\n--- PASS: TestMin\nPASS" }
]
```

What is in the new list, and why:

| Part | Why |
|---|---|
| System message, built again | Your instructions and memory must never be lost, and may have changed |
| Your request, word for word | A summary could change what you asked for |
| The summary | What was done and what is left |
| The todo list, word for word | The plan must not be lost |
| The newest messages, word for word | The model is in the middle of something; a summary would lose the details |

The code is `compact`. `recentStart` finds where the newest messages begin. They must not begin with a tool result, because a result without its call is an error for the provider.

**A mistake we made here:** the first version put your request *after* the summary. The model then started the finished task again after every compaction, until it reached `maxSteps`. Now the summary comes after the request, and says not to repeat finished work.

---

## The cache: why not clean up on every step?

A provider keeps the start of your last request for a short time, and charges less if the next one **starts exactly the same**. Changing an old message breaks this. The same run again:

| Request | Tokens | From cache | |
|---|---|---|---|
| 6 | 9,504 | 7,848 | only the end is new |
| 7 | 11,160 | 9,504 | only the end is new |
| *old results cleared* | | | |
| 8 | 9,638 | **0** | the start has changed |
| 9 | 11,294 | 9,638 | the cache works again |

So the rule is: **only add at the end, and when you must clean up, clean up a lot at once.** This is also why tinycode sends the tools in the same order every time, and has no clock in the system prompt.

Most providers do this by themselves. Anthropic does it only if you ask, because there the first writing costs 25% more (reading later costs 90% less). So for its models, tinycode adds one line to every request:

```json
{ "model": "anthropic/...", "cache_control": { "type": "ephemeral" }, "messages": ["..."] }
```

In a real run of three calls with `anthropic/claude-haiku-5.5`, the third had 2,486 tokens, and 2,351 of them came from the cache.

That is `cacheFor` in [model.go](../model.go). Some Qwen models need a mark inside a message instead; tinycode does not do that.

There is one more reason not to touch old messages. Some models sign their reasoning together with everything before it, and refuse it if that has changed. So after a clean-up, `withoutReasoning` removes the reasoning from every message after the change.

## Where it is in the code

| What | Function in [context.go](../context.go) |
|---|---|
| Decide what to do, before every call | `shrink` |
| Way 3 | `clearOldResults` |
| Way 4, also `/compact` | `compact` |
| Where the newest messages start | `recentStart` |
| Remove reasoning after a change | `withoutReasoning` |

**Try it:** put `{"clearAt": 3000, "compactAt": 6000}` in `.tinycode/settings.json`, start `tinycode -show`, and let it read some files.

Next: [Memory](memory.md)
