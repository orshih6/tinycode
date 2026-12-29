# Background commands

**The idea:** a normal command ends, and then the model gets its output. A web server never ends. If the agent had to wait for it, it would wait forever. So such a command runs **in the background**: the agent gets a number at once, goes on working, and looks at the output later.

## The big picture

```mermaid
sequenceDiagram
    participant M as Model
    participant H as Harness
    participant S as Web server
    M->>H: bash "python3 -m http.server 8765", background
    H->>S: start
    H-->>M: job 1 is running
    M->>H: fetch http://localhost:8765/go.mod
    H->>S: GET /go.mod
    S-->>M: the file
    M->>H: job 1, stop
    H->>S: stop
    H-->>M: job 1 has ended + its last output
```

## The raw JSON

From a real run. Start it:

```json
{ "name": "bash", "arguments": "{\"background\":\"true\",\"command\":\"python3 -m http.server 8765\"}" }
```
```json
{ "role": "tool", "tool_call_id": "call-d3cf", "content": "job 1 is running\n(no output yet)" }
```

Later, stop it. The model also sees what the server has written:

```json
{ "name": "job", "arguments": "{\"id\":1,\"stop\":\"true\"}" }
```
```json
{ "role": "tool", "tool_call_id": "call_01a2", "content": "job 1 has ended (signal: killed)\n::1 - - [28/Dec/2026 15:08:54] \"GET /go.mod HTTP/1.1\" 200 -" }
```

## Small decisions

- **Wait one second.** Many commands fail at once, for example because the port is in use. Then the model sees the error immediately, not five steps later.
- **Keep only the end** of the output, 10 KB. A server can write for hours.
- **Stop everything at the end.** When you quit tinycode, or close the window, its background commands stop too. Ctrl-C stops only the current turn, not them.

## When a job ends

A test that runs for ten minutes ends while the model does something else. How does the model hear of it? Nobody can interrupt a model: it sees only the list, and only when we call it. So before every call the harness looks for jobs that have ended, and adds a message. From a real run:

```json
{ "role": "user", "content": "[Message from the harness, not from the user: job 1 has ended (exit status 3): sleep 4; echo finished; exit 3. The job tool shows its output.]" }
```

- **Why `user`?** The API has no role for "something happened". So the text itself says who wrote it.
- **Only once**, and not if the model has already seen the end in a result.
- **Without the output.** The model gets it with the `job` tool, if it needs it.
- **It does not wake the model up.** If a job ends while tinycode waits for you, the model hears of it together with your next request.

You can look too: type `/jobs`.

**Note:** in the [sandbox](sandbox.md) without network, a web server cannot start.

## The code

[jobs.go](../jobs.go). `start` runs the command, `look` returns its state, and `addJobNews` tells the model what has ended. A command can start other programs, so all of them get one **process group**, and `stop` ends the whole group.

Next: [Web pages and images](web-and-images.md)
