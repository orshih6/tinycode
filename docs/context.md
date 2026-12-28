# How the context is managed

The **context** is everything the model sees: the message list. It is sent again on every call, so it matters for three reasons:

- **Cost**: a longer list costs more, on every step.
- **Limit**: every model has a maximum size.
- **Quality**: old, useless text makes it harder for the model to find what matters.

tinycode shows its size after every answer:

```
[context 1573 tokens, 1408 from cache · $0.0002 so far]
```

For the JSON of each step, read [Compaction and memory, step by step](context-example.md).

## 1. Cut long tool output

One `cat` of a big file could fill the context. `truncate` in [tools.go](../tools.go) keeps the first and last 15 KB and cuts the middle. The end matters because errors are often there.

## 2. Compaction: replace the list with a summary

```mermaid
flowchart LR
    subgraph before ["Before: too long"]
        direction TB
        S1["system"] --> M1["user, assistant, tool,<br/>assistant, tool, ..."]
    end
    subgraph after ["After: short"]
        direction TB
        S2["system"] --> M2["user: your latest request<br/>+ summary of the work"]
    end
    before -->|"ask the model for a summary"| after
```

`compact` in [context.go](../context.go) runs when the context has more than `compactAt` tokens (see `settings.json`), or when you type `/compact`.

A summary **loses details**. So your latest request is kept word for word, and compaction waits until it is needed.

Two things learned by running it:

- **The order matters.** The first version put the request *after* the summary. The model then started the finished task again after every compaction, until it reached `maxSteps`. Now the summary comes last, and says not to repeat finished work.
- **Too early costs more.** The same task cost about $0.0005 without compaction, and up to $0.0029 with a limit of only 1500 tokens, because every summary is another call and the cache is lost.

## 3. Memory: facts that live longer than one chat

```mermaid
flowchart LR
    A["You: remember that we use tabs"] --> B["remember tool"]
    B --> C[".tinycode/memory.md"]
    C -->|"next chat"| D["system prompt"]
```

The model still remembers nothing. The harness writes a line to a file, and puts the file into the system prompt of the next chat. You can read, edit or delete that file. `AGENTS.md` and `CLAUDE.md` work the same way, but you write them yourself.

## 4. Prompt caching: do not change the start

Providers can keep the start of a request for a short time and charge less for it. This works only if the start is **exactly the same** as before. So tinycode:

- only adds messages at the end, and never edits old ones
- sends the tools in the same order every time
- does not put the time in the system prompt
- loads a new memory in the *next* chat, not in this one

Compaction breaks this rule on purpose: the cache is lost once, but the list becomes much shorter.

## What tinycode does not do

- **Saved sessions**: write the list to a file and continue tomorrow.
- **Sub-agents**: give a side task its own empty list, and keep only its answer.
- **Clearing old tool results**: remove only the old outputs, which are the biggest part, and keep the rest.
