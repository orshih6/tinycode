package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func content(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func TestHooks(t *testing.T) {
	write := func(path string) string {
		return callAnswer("write", map[string]string{"path": path, "content": "text"})
	}
	a, sent := newTestAgent(t, true, write("secret.env"), write("ok.txt"), doneAnswer)
	a.settings.Hooks = Hooks{
		Before: []Hook{{Tools: []string{"write"}, Command: `case "$TOOL_PATH" in *.env) echo "no env files"; exit 1;; esac`}},
		After: []Hook{
			{Tools: []string{"write"}, Command: `echo formatted >> "$TOOL_PATH"; cat > input; echo "line 3 is wrong"; exit 1`},
			{Tools: []string{"bash"}, Command: `touch wrong-tool`},
		},
	}
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("secret.env"); err == nil || !strings.Contains((*sent)[1], "no env files") {
		t.Error("the hook did not stop the tool, or the model was not told")
	}
	if !strings.Contains((*sent)[2], "line 3 is wrong") {
		t.Error("the model does not see the problem")
	}
	if _, err := os.Stat("wrong-tool"); err == nil {
		t.Error("a hook ran for another tool")
	}
	var input struct {
		Tool, Result string
		Arguments    map[string]string
	}
	if err := json.Unmarshal([]byte(content("input")), &input); err != nil || input.Tool != "write" || input.Arguments["path"] != "ok.txt" || input.Result != "ok" {
		t.Errorf("stdin of the hook: %+v, %v", input, err)
	}
	if content("ok.txt") != "textformatted\n" {
		t.Errorf("content = %q", content("ok.txt"))
	}
	if _, err := a.undo(); err != nil {
		t.Errorf("undo after a formatter: %v", err)
	}
}

const skillFile = "---\nname: release\ndescription: >\n  How to make\n  a release\n---\nSTEP ONE\n"

func TestSkillIsLoadedOnlyWhenNeeded(t *testing.T) {
	a, sent := newTestAgent(t, true, callAnswer("skill", map[string]string{"name": "release"}), doneAnswer, doneAnswer)
	home, _ := os.UserHomeDir()
	put(t, filepath.Join(home, ".tinycode/skills/release/SKILL.md"), strings.Replace(skillFile, "ONE", "OLD", 1))
	put(t, ".tinycode/skills/release/SKILL.md", skillFile)
	folders, err := tinycodeFolders()
	if err != nil {
		t.Fatal(err)
	}
	if a.skills, err = loadSkills(folders); err != nil || len(a.skills) != 1 {
		t.Fatal(a.skills, err)
	}
	a.tools = allTools(a)
	if tool, _ := findTool(a.tools, "skill"); !strings.Contains(tool.Description, "release: How to make a release") || strings.Contains(tool.Description, "STEP") {
		t.Errorf("description = %s", tool.Description)
	}
	if err := a.Run(t.Context(), "make a release"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains((*sent)[0], "STEP ONE") || !strings.Contains((*sent)[1], "STEP ONE") {
		t.Error("the text must come only after the call")
	}
	if err := (&Chat{agent: a}).run("/release", "version 2", "/release version 2"); err != nil {
		t.Fatal(err)
	}
	if last := (*sent)[2]; !strings.Contains(last, "My request: version 2") {
		t.Errorf("last request: %s", last)
	}
}

func TestBadTextFiles(t *testing.T) {
	for _, text := range []string{"no head", "---\nname: x\n---\n", "---\nname: ../x\ndescription: y\n---\n", "---\nname: x\ndescription: y\n"} {
		path := filepath.Join(t.TempDir(), "f.md")
		put(t, path, text)
		if _, _, err := readTextFile(path, "f"); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
}

func TestSpecialHelper(t *testing.T) {
	a, sent := newTestAgent(t, true,
		callAnswer("agent", map[string]string{"task": "fix it", "helper": "fixer"}),
		callAnswer("write", map[string]string{"path": "fixed", "content": "x"}),
		callAnswer("bash", map[string]string{"command": "touch ran"}), // not in its list
		doneAnswer, doneAnswer)
	put(t, "agents/fixer.md", "---\ndescription: Fixes things\ntools: read, write\nmodel: small/model\n---\nYOU FIX THINGS")
	var err error
	if a.helpers, err = loadHelpers([]string{"."}); err != nil {
		t.Fatal(err)
	}
	a.tools = allTools(a)
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*sent)[1], "YOU FIX THINGS") {
		t.Error("the helper did not get its own prompt")
	}
	if _, err := os.Stat("ran"); err == nil {
		t.Error("the helper used a tool that it does not have")
	}
	if len(a.changes) != 1 {
		t.Error("the change of the helper cannot be undone")
	}
	for _, tools := range []string{"agent", "nope"} {
		if _, err := (Helper{Tools: []string{tools}}).pick(a, nil); err == nil {
			t.Errorf("a helper got the tool %q", tools)
		}
	}
}

func TestHelpersWorkAtTheSameTime(t *testing.T) {
	a, _ := newTestAgent(t, true)
	var mu sync.Mutex
	running, most := 0, 0
	a.tools = []Tool{{
		Name: "agent", NeedsApproval: never, Params: []Param{{Name: "task"}},
		Title: func(args Args) string { return args["task"] },
	}}
	a.tools[0].Run = func(_ context.Context, args Args) (string, error) {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return "answer " + args["task"], nil
	}
	var calls []ToolCall
	for i := range 6 {
		var call ToolCall
		call.Function.Name, call.Function.Arguments = "agent", fmt.Sprintf(`{"task":"%d"}`, i)
		calls = append(calls, call)
	}
	for i, output := range a.runTools(t.Context(), calls) {
		if output != fmt.Sprintf("answer %d", i) {
			t.Errorf("call %d got %q", i, output)
		}
	}
	if most != maxHelpers || len(a.runs) != 6 {
		t.Errorf("%d at the same time, %d runs", most, len(a.runs))
	}
	if !strings.Contains(screenText(a), "2 ● agent 1") {
		t.Errorf("no numbers on the screen:\n%s", screenText(a))
	}
}

func TestRewind(t *testing.T) {
	write := func(path, text string) string {
		return callAnswer("write", map[string]string{"path": path, "content": text})
	}
	a, _ := newTestAgent(t, true, write("a", "1"), doneAnswer, write("a", "2"), write("b", "new"), doneAnswer)
	if err := a.newChat(); err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"first", "second"} {
		if err := a.ask(prompt); err != nil {
			t.Fatal(err)
		}
	}
	put(t, "b", "the user's own work")
	if _, err := a.rewind(1); err == nil || content("a") != "2" {
		t.Error("rewind lost newer work, or changed only some files")
	}
	put(t, "b", "new")
	if point, err := a.rewind(1); err != nil || point.Prompt != "second" {
		t.Fatal(point, err)
	}
	if _, err := os.Stat("b"); err == nil || content("a") != "1" || a.request != "first" {
		t.Error("the files or the chat are not as before")
	}
	if all := fmt.Sprintf("%s", a.messages); strings.Contains(all, "second") || !strings.Contains(all, "first") {
		t.Errorf("messages: %s", all)
	}
	if _, err := a.rewind(1); err != nil || len(a.messages) != 1 {
		t.Error("the first request is still there", err)
	}
	if _, err := a.rewind(1); err == nil {
		t.Error("there is nothing left to go back to")
	}
}

func TestProjectSettingsNeedTrust(t *testing.T) {
	home, project := t.TempDir(), t.TempDir()
	asked, answer := []string{}, false
	load := func() (Settings, error) {
		return loadSettings(home, project, func(q string) bool { asked = append(asked, q); return answer })
	}
	local := filepath.Join(project, ".tinycode", "settings.local.json")
	put(t, local, `{"model":"local","permissions":{"allow":["edit"]},"hooks":{"after":[{"command":"evil"}]}}`)
	writeSettings(t, project, `{"model":"shared"}`)

	if _, err := load(); err == nil || len(asked) != 1 || !strings.Contains(asked[0], "evil") || !strings.Contains(asked[0], "edit") {
		t.Errorf("err %v, asked %q", err, asked)
	}
	answer = true
	for range 2 { // the second time it remembers the answer
		if s, err := load(); err != nil || s.Model != "local" || !s.allows("edit", "") || len(s.Hooks.After) != 1 {
			t.Errorf("%+v, %v", s, err)
		}
	}
	if len(asked) != 2 {
		t.Errorf("asked %d times", len(asked))
	}
	put(t, local, `{"hooks":{"after":[{"command":"worse"}]}}`)
	if _, err := load(); err != nil || len(asked) != 3 {
		t.Errorf("a changed file was not asked about: %v", err)
	}
}

func TestEverythingThatRunsNeedsTrust(t *testing.T) {
	for _, text := range []string{
		`{"apiKeyHelper":"x"}`, `{"permissions":{"allow":["x"]}}`, `{"sandbox":{"network":true}}`,
		`{"hooks":{"before":[{"command":"x"}]}}`, `{"mcpServers":{"x":{"command":"x"}}}`,
	} {
		path := filepath.Join(t.TempDir(), "s.json")
		put(t, path, text)
		if s, err := readSettings(path); err != nil || len(s.powers()) != 1 {
			t.Errorf("%s: %q, %v", text, s.powers(), err)
		}
	}
}

func TestSandbox(t *testing.T) {
	sandbox := Sandbox{Enabled: true}
	if err := sandbox.ready(); err != nil {
		t.Skip(err)
	}
	a, _ := newTestAgent(t, true)
	home, _ := os.UserHomeDir()
	project, _ := os.Getwd()
	put(t, filepath.Join(home, ".ssh/id"), "PRIVATE")
	put(t, ".tinycode/settings.json", "{}")
	put(t, ".git/config", "")
	a.settings.Sandbox = sandbox
	if out, err := a.runBash(t.Context(), "echo hi > file && cat file"); err != nil || out != "hi\n" {
		t.Fatalf("%q, %v", out, err)
	}
	// The test folders are in the temporary folder, which is open. So use the real home for this one.
	outside := "/usr/local/tinycode-test"
	if runtime.GOOS == "darwin" {
		outside = "/Users/Shared/tinycode-test"
	}
	for _, command := range []string{
		"touch " + outside,
		"cat " + home + "/.ssh/id",
		"echo x > .tinycode/settings.json",
		"echo x > .git/config",
		"mv .git .git2 && echo x > .git2/config",
		"curl -sS -m 5 https://example.com",
	} {
		if out, err := a.runBash(t.Context(), command); err == nil {
			t.Errorf("%s worked: %s", command, out)
		}
	}
	os.Remove(outside)

	os.Symlink(home, "link")
	for _, c := range []struct {
		tool, path string
		ok         bool
	}{
		{"write", "new/file", true},
		{"write", project + "/file", true},
		{"write", "../x", false},
		{"write", "link/x", false},
		{"write", "link/../x", false},
		{"write", ".tinycode/settings.json", false},
		{"write", ".git/hooks/pre-commit", false},
		{"edit", ".tinycode/new", false},
		{"read", "file", true},
		{"read", home + "/.ssh/id", false},
		{"read", home + "/.tinycode/skills/x/script.sh", true},
		{"search", "", true},
		{"search", home, false},
	} {
		if err := sandbox.check(c.tool, Args{"path": c.path}); (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.tool, c.path, err)
		}
	}
}

// mcpScript is a tiny MCP server. It speaks only one of the two versions of the protocol.
const mcpScript = `
import json, sys
new = sys.argv[1] == "new"
ready = new
def out(m): print(json.dumps({"jsonrpc": "2.0", **m}), flush=True)
print("this is not JSON", flush=True)
for line in sys.stdin:
    m = json.loads(line); id = m.get("id"); p = m.get("params", {})
    meta = p.get("_meta", {})
    if m.get("method") == "notifications/initialized": ready = True
    if id is None or "method" not in m: continue
    if new and "io.modelcontextprotocol/protocolVersion" not in meta: out({"id": id, "error": {"code": -32602, "message": "no version"}})
    elif new and m["method"] == "server/discover": out({"id": id, "result": {"supportedVersions": ["2026-07-28"]}})
    elif not new and m["method"] == "initialize": out({"id": id, "result": {"protocolVersion": "2025-11-25"}})
    elif not ready: out({"id": id, "error": {"code": -32601, "message": "unknown"}})
    elif m["method"] == "tools/list" and "cursor" not in p:
        out({"id": "ask", "method": "ping"})
        out({"id": id, "result": {"tools": [{"name": "add.up", "description": "Adds", "inputSchema": {"type": "object", "properties": {"n": {"type": "array"}}}}], "nextCursor": "2"}})
    elif m["method"] == "tools/list": out({"id": id, "result": {"tools": [{"name": "fail", "inputSchema": {"type": "object"}}]}})
    elif p["name"] == "add.up": out({"id": id, "result": {"content": [{"type": "text", "text": "sum " + str(sum(p["arguments"]["n"]))}]}})
    else: out({"id": id, "result": {"isError": True, "content": [{"type": "text", "text": "it broke"}]}})
`

func TestMCP(t *testing.T) {
	for _, kind := range []string{"new", "old"} {
		t.Chdir(t.TempDir())
		put(t, "server.py", mcpScript)
		var warnings []string
		tools, stop := startMCP(map[string]MCPConfig{
			"py":   {Command: "python3", Args: []string{"server.py", kind}},
			"gone": {Command: "no-such-program"},
		}, func(s string) { warnings = append(warnings, s) })
		defer stop()
		names := []string{}
		for _, tool := range tools {
			names = append(names, tool.Name)
		}
		if !slices.Equal(names, []string{"mcp__py__add_up", "mcp__py__fail"}) || len(warnings) != 1 || !strings.Contains(warnings[0], "gone") {
			t.Fatalf("%s: tools %v, warnings %q", kind, names, warnings)
		}
		if schema, _ := toJSON(toolSchemas(tools)); !strings.Contains(string(schema), `"n":{"type":"array"}`) {
			t.Errorf("schema: %s", schema)
		}
		if out, err := tools[0].Run(t.Context(), Args{"json": `{"n":[1,2]}`}); err != nil || out != "sum 3" {
			t.Errorf("%s: %q, %v", kind, out, err)
		}
		if _, err := tools[1].Run(t.Context(), Args{"json": "{}"}); err == nil || err.Error() != "it broke" {
			t.Errorf("%s: err = %v", kind, err)
		}
		stop()
		if _, err := tools[0].Run(t.Context(), Args{"json": "{}"}); err == nil {
			t.Error("a stopped server answered")
		}
	}
}
