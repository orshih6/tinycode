# MCP

**The idea:** you want the agent to use GitHub, a browser or your database. You could write a new tool in Go for each of them. But then every agent needs its own version of every tool. **MCP** (Model Context Protocol) is a standard: somebody writes the tools once, as a separate program called a **server**, and every agent can use them.

It is like USB for tools.

## The big picture

```mermaid
flowchart LR
    M["Model"] <-->|"HTTP"| H["tinycode"]
    H <-->|"stdin / stdout<br/>one line of JSON<br/>for each message"| S1["MCP server: time"]
    H <--> S2["MCP server: github"]
    S2 <--> G["github.com"]
```

**The model does not know what MCP is.** It sees a normal tool with a long name. The harness translates.

## An example

In `settings.json`, in the same form as Claude Code:

```json
{
  "mcpServers": {
    "time": { "command": "uvx", "args": ["mcp-server-time"] }
  }
}
```

tinycode starts the program and asks it for its tools. Each tool gets the name `mcp__<server>__<tool>`, so two servers can have a tool with the same name. A key for the server goes in `"env": { "NAME": "value" }`; put it in your own file, not in the project's.

## The raw JSON

These messages go between tinycode and the server, one per line. They are from a real run with the test server `@modelcontextprotocol/server-everything`, shortened.

**1. What do you speak?**

```json
{ "jsonrpc": "2.0", "id": 1, "method": "server/discover",
  "params": { "_meta": { "io.modelcontextprotocol/protocolVersion": "2026-07-28" } } }
```
```json
{ "jsonrpc": "2.0", "id": 1, "result": { "supportedVersions": ["2026-07-28"] } }
```

**2. Which tools do you have?**

```json
{ "jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": { "_meta": { "...": "..." } } }
```
```json
{ "jsonrpc": "2.0", "id": 2, "result": { "tools": [
  { "name": "get-sum", "description": "Returns the sum of two numbers", "inputSchema": { "type": "object", "properties": { "a": { "type": "number" }, "b": { "type": "number" } } } }
] } }
```

`inputSchema` is already in the form that the model needs. We only pass it on.

**3. The model calls the tool.** This is the normal tool call, over HTTP:

```json
{ "id": "call-4fdd", "type": "function", "function": { "name": "mcp__everything__get-sum", "arguments": "{\"a\":17,\"b\":25}" } }
```

**4. We ask the server to run it:**

```json
{ "jsonrpc": "2.0", "id": 3, "method": "tools/call",
  "params": { "name": "get-sum", "arguments": { "a": 17, "b": 25 }, "_meta": { "...": "..." } } }
```
```json
{ "jsonrpc": "2.0", "id": 3, "result": { "resultType": "complete", "content": [{ "type": "text", "text": "The sum of 17 and 25 is 42." }] } }
```

**5. The text goes into the message list:**

```json
{ "role": "tool", "tool_call_id": "call-4fdd", "content": "The sum of 17 and 25 is 42." }
```

The `id` connects an answer to its question. So several calls can wait at the same time, and the answers can come in any order.

## Old and new servers

In July 2026 the protocol changed. Before, a client had to send a greeting (`initialize`) at the start. Now every request has the version in `_meta`, and there is no greeting. Many servers are still old, so tinycode tries the new way first. If it gets an unknown error or no answer, it sends the greeting:

```json
{ "jsonrpc": "2.0", "id": 2, "method": "initialize",
  "params": { "protocolVersion": "2025-11-25", "capabilities": {}, "clientInfo": { "name": "tinycode", "version": "1" } } }
```

## Tools are not free

The description of every tool is sent with **every** request. This one server has 23 tools. With a small question, the first request was:

| | Tools sent | Input tokens |
|---|---|---|
| Without MCP | 9 | 1,387 |
| All 23 tools of the server | 32 | 5,072 |

About 3,700 tokens more, before you have asked anything.

So when the descriptions are long (more than 6 KB), tinycode sends only the **names**, inside one tool called `load_tools`:

```json
{
  "name": "load_tools",
  "description": "Load tools before you can use them. These are available:\n- mcp__everything__echo: Echoes back the input string\n- mcp__everything__get-sum: Returns the sum of two numbers\n- ..."
}
```

The model loads what it needs, and calls it in the next step:

```json
{ "name": "load_tools", "arguments": "{\"names\": \"mcp__everything__get-sum\"}" }
```
```json
{ "name": "mcp__everything__get-sum", "arguments": "{\"a\":17,\"b\":25}" }
```

The same question then started with **2,383** tokens. (tinycode itself had three more tools by then, so the real saving is a little larger.)

It is the same idea as [skills](skills.md): a short list first, the details only when needed. The price is one more step. And when the tool list changes, the provider's [cache](context.md) is lost once.

## Safety

- A server is a program on your computer, with all your rights. The [sandbox](sandbox.md) does not cover it. Use only servers you trust.
- Its tools always ask you, also when the server says that they only read. We cannot check that.
- What a tool returns is text from somewhere else, for example a GitHub comment. It can contain instructions for the model. This is called **prompt injection**, and it is a good reason not to use `-yolo` here.

## The code

[mcp.go](../mcp.go). In this order: `startMCP`, `greet`, `tools`, `use`, and `call`, which sends a request and waits for the answer. `offer` and `loadTools` send only the names.

What is left out: servers on the web (only programs on your computer work), pictures from a server, and servers that ask you something in the middle of a call.

Next: [Sandbox](sandbox.md)
