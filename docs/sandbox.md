# Sandbox and trust

Two different questions:

- **Sandbox:** what can the *agent* do, even if it makes a mistake?
- **Trust:** what can a *project that you downloaded* do?

## Sandbox

**The idea:** asking you before every command is safe, but after the 50th question you say yes without reading. A sandbox is a wall made by the operating system. Inside it the agent can do less, so a mistake costs less.

```json
{ "sandbox": { "enabled": true } }
```

```mermaid
flowchart TD
    A["bash command"] --> S["sandbox-exec (macOS)<br/>bwrap (Linux)"]
    S --> P["Project folder:<br/>read and write"]
    S --> T["Temporary folder:<br/>read and write"]
    S --> O["Other files:<br/>read only"]
    S -.->|blocked| K["~/.ssh, ~/.aws,<br/>your settings and chats"]
    S -.->|blocked| N["Network"]
    S -.->|blocked| G[".tinycode, .git/hooks,<br/>.git/config"]
```

From a real run:

| Command | Result |
|---|---|
| `curl https://example.com` | `Could not resolve host: example.com` |
| `touch ~/tinycode-escape` | `Operation not permitted` |
| `ls ~/.ssh` | `Operation not permitted` |

`"network": true` opens the network, for example for `npm install`. It is all or nothing; bigger agents have a list of allowed websites.

### How it works

tinycode does not check the command. That cannot work: there are too many ways to write the same thing. It only puts another program in front of it:

```text
bash -c "go test ./..."
```
becomes, on macOS (shortened):
```text
sandbox-exec -D PROJECT=/project -p "
  (version 1)
  (allow default)
  (deny file-write*)
  (allow file-write* (subpath (param \"PROJECT\")) ...)
  (deny network*)
" bash -c "go test ./..."
```

The system then checks every file and every connection, also those of programs that the command starts.

### Why protect `.git/hooks`?

It is in the project, but the code in it runs **later, outside of the sandbox**, when you type `git commit`. A command that can write there can leave the sandbox. The first version here had such a hole: a command could rename `.git` and make a new one. A test found it.

### What it does not cover

- `read`, `write`, `edit` and `search` run inside tinycode, so the system does not stop them. tinycode checks their paths itself: only the project.
- [Hooks](hooks.md) and [MCP servers](mcp.md) are your own programs. They run outside.
- What the agent can read, it can send to the model's provider.
- Code that it writes in the project is normal code. When *you* run it, there is no sandbox.

It is a good wall against mistakes. Against somebody who wants to break out, use a virtual machine.

## Trust

`settings.json` in a project can start programs: hooks, MCP servers, `apiKeyHelper`. It can also say "never ask about `bash`". So a project from the internet could run anything, only because you typed `tinycode` in its folder.

tinycode shows you these settings and asks once:

```text
/project/.tinycode/settings.json wants to:
- run after write, edit: gofmt -w "$TOOL_PATH"
- start the MCP server time: {"command":"uvx","args":["mcp-server-time"]}
Say yes only if you know this project.
  trust it? [y]es / [n]o:
```

Your answer is saved in `~/.tinycode/trusted.json`, together with the list. If the list changes, tinycode asks again. This matters: the agent can edit files in the project, and so it could give *itself* more rights.

`-yolo` does not answer this question. If you say no, tinycode stops.

**Note:** the list has the commands, not the files behind them. If a hook runs `./check.sh`, a change in `check.sh` does not ask again.

## The code

| | |
|---|---|
| `wrap`: put the sandbox in front of a command | [sandbox.go](../sandbox.go) |
| `check`: the paths of the file tools | [sandbox.go](../sandbox.go) |
| `powers`: everything that needs your yes | [trust.go](../trust.go) |
| `Trust.check`: ask, and remember the answer | [trust.go](../trust.go) |

Next: [Claude Code compared](claude-code.md)
