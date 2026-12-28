# Compaction and memory, step by step

Two small examples with the JSON that is sent. They come from a real chat; long texts and a few messages are left out, and `model` and `tools` are not shown because they are the same every time.

First read [What is sent to the provider](api-calls.md) if you have not yet.

| | Compaction | Memory |
|---|---|---|
| Problem | The chat is too long | A new chat knows nothing |
| Answer | Replace old messages with a summary | Save a fact in a file |
| Lives until | The end of this chat | You delete it |

---

# Example 1 · Compaction

You say *"My lucky number is 47"*, talk some more, and then type `/compact`.

## Step 1 · Before: the list is long

```json
{
  "messages": [
    { "role": "system",    "content": "You are a coding agent..." },
    { "role": "user",      "content": "My lucky number is 47." },
    { "role": "assistant", "content": "Noted. Lucky number 47." },
    { "role": "user",      "content": "Remember that I like short answers." },
    { "role": "assistant", "content": "Saved." }
  ]
}
```

In the real chat this was 9 messages and **1314 tokens**. All of it is sent on every call.

## Step 2 · tinycode asks the model for a summary

This is a normal API call. The only new thing is the **last message**, which tinycode writes, not you.

```json
{
  "messages": [
    { "role": "system",    "content": "You are a coding agent..." },
    { "role": "user",      "content": "My lucky number is 47." },
    { "role": "assistant", "content": "Noted. Lucky number 47." },
    { "role": "user",      "content": "Remember that I like short answers." },
    { "role": "assistant", "content": "Saved." },
    { "role": "user",      "content": "Stop and write a summary of this conversation..." }
  ]
}
```

The provider answers:

```json
{
  "finish_reason": "stop",
  "message": {
    "role": "assistant",
    "content": "- The user's lucky number is 47.\n- The user likes short answers. Saved to memory.\n- Nothing is left to do."
  }
}
```

## Step 3 · After: the old messages are gone

tinycode throws the old list away and starts a new one. Then you ask *"What is my lucky number?"*

```json
{
  "messages": [
    { "role": "system", "content": "You are a coding agent..." },
    { "role": "user",   "content": "My latest request was: ...\n\nThe earlier messages were replaced by this summary:\n- The user's lucky number is 47.\n- The user likes short answers..." },
    { "role": "user",   "content": "What is my lucky number?" }
  ]
}
```

The provider answers:

```json
{
  "finish_reason": "stop",
  "message": { "role": "assistant", "content": "47." }
}
```

It knows 47 **only because the summary says so**. If the summary had left it out, it would be lost.

---

# Example 2 · Memory

## Step 1 · You ask it to remember

```json
{
  "messages": [
    { "role": "system", "content": "You are a coding agent..." },
    { "role": "user",   "content": "Remember that I like short answers." }
  ]
}
```

The model asks for the `remember` tool, in the same way as it asks for `bash`:

```json
{
  "finish_reason": "tool_calls",
  "message": {
    "role": "assistant",
    "tool_calls": [
      {
        "id": "call-5680",
        "type": "function",
        "function": {
          "name": "remember",
          "arguments": "{\"fact\": \"User prefers short answers.\"}"
        }
      }
    ]
  }
}
```

## Step 2 · Your laptop writes a file

No API call here. tinycode adds one line to `.tinycode/memory.md`:

```markdown
- User prefers short answers.
```

## Step 3 · A new chat

You type `/clear`, or come back tomorrow. The message list is empty again, but tinycode reads the file and puts it **into the system message**:

```json
{
  "messages": [
    { "role": "system", "content": "You are a coding agent...\n\nFacts you saved in earlier chats:\n\n- User prefers short answers." },
    { "role": "user",   "content": "What do you know about me?" }
  ]
}
```

The provider answers:

```json
{
  "finish_reason": "stop",
  "message": { "role": "assistant", "content": "Only one thing saved: you prefer short answers." }
}
```

It does **not** know the lucky number any more. That was only in the old chat, and nobody saved it to the file.

---

# What about the cache?

The provider can reuse the start of a request if it is exactly the same as last time, and charges less for that part. Real numbers from this chat:

| Call | Input tokens | From cache | Why |
|---|---|---|---|
| Just before `/compact` | 1310 | 1280 | Only the end was new |
| Asking for the summary | 1394 | 1280 | Only the last message was new |
| First call after `/compact` | 1027 | 0 | The list is different now |

So compaction makes the list shorter, but the first call after it gets no help from the cache. In a chat this small it is not worth it; at 100,000 tokens it is.

# The one idea

**The model knows only what is in `messages`.** Compaction, memory and `CLAUDE.md` are all ways to choose what goes into that list.

Try it: run `tinycode -show`, and look at the messages after `/compact` and after `/clear`. The code is in [context.go](../context.go).
