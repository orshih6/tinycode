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
    A["bash, read,<br/>write, edit"] --> S["sandbox-exec (macOS)<br/>bwrap (Linux)"]
    S --> P["Project folder:<br/>read and write"]
    S --> T["Temporary folder:<br/>read and write"]
    S --> O["Other files:<br/>read only"]
    S -.->|blocked| K["~/.ssh, ~/.aws,<br/>your settings and chats"]
    S -.->|blocked| N["Network"]
    S -.->|blocked| G[".tinycode, and the parts of .git<br/>that can start programs"]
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

### Why do `read` and `write` need it too?

They run inside tinycode, not in a command. The first version only checked their path: is it in the project? A review broke that in two ways:

- A command in the background changed a link all the time: now it points to a file in the project, now to `~/.ssh`. Sometimes the check saw the first one, and the tool then opened the second one.
- On a Mac, `.Git/Config` and `.git/config` are the same file, but not the same text.

So now a small program (`cat`) opens the file **inside the same sandbox**, and the system decides. The check is still there, but only for a clear message.

> Do not check a name and then use it. Let the one who opens the file decide.

### Why protect `.git/hooks`?

It is in the project, but the code in it runs **later, outside of the sandbox**, when you type `git commit`. A command that can write there can leave the sandbox. The first version here had such a hole: a command could rename `.git` and make a new one. A test found it. The second version had one too: a small file, `.git/commondir`, tells git to take its hooks from another folder. A review found that.

### What it does not cover

- **Other files can be read** by commands, for example `~/.npmrc` or `../.env`. Only the folders with the best-known secrets are blocked. The list is `secrets` in [sandbox.go](../sandbox.go).
- A repository *inside* your project (`sub/.git`) is not protected. Look before you use git in a folder that the agent made. The same is true for a rebase that it has started.
- **On Linux**, only what exists already is protected. If there is no `.tinycode` folder yet, a command can make one. A program can also talk to others through a socket in the temporary folder.
- [Hooks](hooks.md) and [MCP servers](mcp.md) are your own programs. They run outside.
- What the agent can read, it can send to the model's provider.
- Code that it writes in the project is normal code. When *you* run it, there is no sandbox.

It is a good wall against mistakes. Against somebody who wants to break out, use a virtual machine.

## Trust

`settings.json` in a project can start programs: hooks, MCP servers, `apiKeyHelper`. It can also say "never ask about `bash`", or choose an expensive model. So a project from the internet could run anything, only because you typed `tinycode` in its folder.

tinycode shows you these settings and asks once:

```text
/project/.tinycode/settings.json wants to:
- run after write, edit: gofmt -w "$TOOL_PATH"
- start the MCP server time: {"command":"uvx","args":["mcp-server-time"]}
Say yes only if you know this project.
Trust it? [y]es  [n]o
```

Your answer is saved in `~/.tinycode/trusted.json`, together with the list. If the list changes, tinycode asks again. This matters: the agent can edit files in the project, and so it could give *itself* more rights.

`-yolo` does not answer this question. If you say no, tinycode stops.

**Note:** the list has the commands, not the files behind them. If a hook runs `./check.sh`, a change in `check.sh` does not ask again.

**Trust is only about settings.** A project also brings text for the model: `AGENTS.md`, `CLAUDE.md`, `.tinycode/memory.md`, skills and helpers. tinycode does not ask about those. Bad text there can try to make the model do something, so do not use `-yolo` in a project you do not know.

## The code

| | |
|---|---|
| `wrap`: put the sandbox in front of a command | [sandbox.go](../sandbox.go) |
| `readFile`, `writeFile`: the file tools, behind the same wall | [sandbox.go](../sandbox.go) |
| `check`: a clear message for a wrong path | [sandbox.go](../sandbox.go) |
| `powers`: everything that needs your yes | [trust.go](../trust.go) |
| `Trust.check`: ask, and remember the answer | [trust.go](../trust.go) |

Next: [Plan mode](plan.md)
