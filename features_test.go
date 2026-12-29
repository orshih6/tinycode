package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
	writeSettings(t, project, `{"maxSteps":7}`)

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
		`{"model":"x"}`, `{"maxCost":2}`, `{"hooks":{"before":[{"command":"x"}]}}`, `{"hooks":{"stop":[{"command":"x"}]}}`, `{"mcpServers":{"x":{"command":"x"}}}`,
	} {
		path := filepath.Join(t.TempDir(), "s.json")
		put(t, path, text)
		if s, err := readSettings(path); err != nil || len(s.powers(Settings{MaxCost: 1})) != 1 {
			t.Errorf("%s: %q, %v", text, s.powers(Settings{MaxCost: 1}), err)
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
	commands := []string{
		"touch " + outside,
		"cat " + home + "/.ssh/id",
		"echo x > .tinycode/settings.json",
		"echo x > .git/config",
		"mv .git .git2 && echo x > .git2/config",
		"curl -sS -m 5 https://example.com",
	}
	if runtime.GOOS == "darwin" { // bwrap cannot protect what does not exist yet
		commands = append(commands, "echo /tmp/x > .git/commondir", "mkdir -p .git/modules/x/hooks")
	} else {
		commands = append(commands, "ls /run/user/*")
	}
	for _, command := range commands {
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

// The file tools must be behind the same wall as bash, also if a link appears
// right after the check of the path. So here nothing checks the path.
func TestSandboxForFileTools(t *testing.T) {
	sandbox := Sandbox{Enabled: true}
	if err := sandbox.ready(); err != nil {
		t.Skip(err)
	}
	a, _ := newTestAgent(t, true)
	a.settings.Sandbox = sandbox
	home, _ := os.UserHomeDir()
	put(t, filepath.Join(home, ".ssh/id"), "PRIVATE")
	put(t, ".git/config", "")
	put(t, ".tinycode/settings.json", "{}")
	os.Symlink(home, "link")
	outside := "/usr/local/tinycode-test"
	if runtime.GOOS == "darwin" {
		outside = "/Users/Shared/tinycode-test"
	}
	defer os.Remove(outside)

	if err := sandbox.writeFile("new/file", []byte("hi\n")); err != nil || content("new/file") != "hi\n" {
		t.Error(err)
	}
	if data, err := sandbox.readFile("new/file"); err != nil || string(data) != "hi\n" {
		t.Errorf("%q, %v", data, err)
	}
	for _, path := range []string{"link/.ssh/id", home + "/.ssh/id"} {
		if data, err := sandbox.readFile(path); err == nil {
			t.Errorf("read %s: %q", path, data)
		}
		if data, err := sandbox.readForSearch(path); err == nil {
			t.Errorf("search %s: %q", path, data)
		}
	}
	paths := []string{outside, ".git/config", ".tinycode/settings.json"}
	if runtime.GOOS == "darwin" { // the disk does not see a difference between these
		paths = append(paths, ".git/commondir", ".Git/Config", ".TINYCODE/settings.json")
	}
	for _, path := range paths {
		if err := sandbox.writeFile(path, []byte("x")); err == nil {
			t.Errorf("wrote %s", path)
		}
	}
	if runtime.GOOS == "darwin" {
		if _, err := a.runBash(t.Context(), "defaults write tinycode-test x y"); err == nil {
			t.Error("changed the settings of macOS")
			_ = exec.Command("defaults", "delete", "tinycode-test").Run()
		}
	}
	if out, err := a.search(t.Context(), "hi", ""); err != nil || out != "new/file:1: hi\n" {
		t.Errorf("%q, %v", out, err)
	}
}

func TestFileListDoesNotRunPrograms(t *testing.T) {
	t.Chdir(t.TempDir())
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	put(t, "a", "")
	_ = exec.Command("git", "config", "core.fsmonitor", "touch ran; false").Run()
	if files := projectFiles(); !slices.Contains(files, "a") {
		t.Error(files)
	}
	if _, err := os.Stat("ran"); err == nil {
		t.Error("a program from the project's git settings ran")
	}
}

func TestDenyAlsoInTheBackground(t *testing.T) {
	a, _ := newTestAgent(t, true)
	a.settings.Permissions.Deny = []string{"bash(touch x)"}
	_, err := a.tryTool(t.Context(), a.screen, &ToolRun{Name: "bash"}, `{"command":"touch x","background":"true"}`)
	if err == nil {
		a.jobs.stopAll()
		t.Error("it ran")
	}
}

func TestTrustQuestionIsShort(t *testing.T) {
	question := ""
	trust := Trust{file: filepath.Join(t.TempDir(), "t"), ask: func(q string) bool { question = q; return false }}
	_ = trust.check("s", []string{"run: evil" + strings.Repeat("\n", 80) + "good"})
	if strings.Count(question, "\n") != 2 || !strings.Contains(question, "evil ↵") {
		t.Errorf("%q", question)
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

// answers is a chat whose user gives these answers.
func answers(a *Agent, lines ...string) *Chat {
	input := make(chan string, len(lines))
	for _, line := range lines {
		input <- line
	}
	close(input)
	return &Chat{agent: a, input: &Input{screen: a.screen, lines: input}}
}

func TestPlanChangesNothingBeforeYes(t *testing.T) {
	write := callAnswer("write", map[string]string{"path": "f", "content": "x"})
	a, sent := newTestAgent(t, true, write, textAnswer("the plan", 5), textAnswer("better plan", 5), write, doneAnswer)
	exists := func() bool { _, err := os.Stat("f"); return err == nil }
	a.tools = append(a.tools, Tool{Name: "unused"})
	if err := answers(a, "use another file", "y").run("/plan", "make f", "/plan make f"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*sent)[1], "plan mode") || !strings.Contains((*sent)[2], "use another file") {
		t.Error("the tool was not refused, or the change was not sent")
	}
	if !exists() || a.planning {
		t.Error("the plan was not done after yes")
	}

	a, sent = newTestAgent(t, true, write, textAnswer("the plan", 5))
	if err := answers(a, "n").run("/plan", "make f", ""); err != nil || exists() || a.planning || len(*sent) != 2 {
		t.Errorf("after no: %v, planning %v", err, a.planning)
	}
}

func TestJobs(t *testing.T) {
	a, _ := newTestAgent(t, true)
	bash, _ := findTool(a.tools, "bash")
	job, _ := findTool(a.tools, "job")
	out, err := bash.Run(t.Context(), Args{"command": "echo ready; sleep 60 & sleep 60", "background": "true"})
	if err != nil || !strings.Contains(out, "job 1 is running") || !strings.Contains(out, "ready") {
		t.Fatalf("%q, %v", out, err)
	}
	if out, _ := bash.Run(t.Context(), Args{"command": "echo bad; exit 3", "background": "true"}); !strings.Contains(out, "has ended (exit status 3)") {
		t.Errorf("an early error is not shown: %q", out)
	}
	if out, err := job.Run(t.Context(), Args{"id": "1", "stop": "true"}); err != nil || !strings.Contains(out, "has ended") {
		t.Errorf("%q, %v", out, err)
	}
	if _, err := job.Run(t.Context(), Args{"id": "9"}); err == nil {
		t.Error("there is no job 9")
	}
	a.jobs.stopAll()
}

func TestAttach(t *testing.T) {
	a, sent := newTestAgent(t, true, doneAnswer, doneAnswer)
	put(t, "a.txt", "TEXT OF A")
	put(t, "secret", "HIDDEN")
	home, _ := os.UserHomeDir()
	put(t, home+"/out.txt", "OUTSIDE")
	a.settings.Permissions.Deny = nil
	if err := a.ask("explain @a.txt, and @a.txt and @" + home + "/out.txt and me@a.txt"); err != nil {
		t.Fatal(err)
	}
	if strings.Count((*sent)[0], "TEXT OF A") != 1 || strings.Contains((*sent)[0], "OUTSIDE") {
		t.Errorf("sent: %s", (*sent)[0])
	}
	a.settings.Permissions.Deny = []string{"read"}
	if err := a.ask("explain @secret"); err != nil || strings.Contains((*sent)[1], "HIDDEN") {
		t.Error("a denied file was attached", err)
	}
}

var onePixel = "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 100)

func TestImages(t *testing.T) {
	a, sent := newTestAgent(t, true, callAnswer("look", map[string]string{"path": "p.png"}), doneAnswer, doneAnswer, doneAnswer)
	put(t, "p.png", onePixel)
	eyes, blind := ModelInfo{ID: "eyes"}, ModelInfo{ID: "blind"}
	eyes.Architecture.Input = []string{"text", "image"}
	a.model.known, a.model.Name = []ModelInfo{eyes, blind}, "eyes"
	var shown strings.Builder
	a.model.Show = func(s string) { shown.WriteString(s) }
	if err := a.Run(t.Context(), "look at p.png"); err != nil {
		t.Fatal(err)
	}
	result, image := strings.Index((*sent)[1], `"role":"tool"`), strings.Index((*sent)[1], "data:image/png;base64,")
	if result < 0 || image < result {
		t.Errorf("the image must come after the tool result: %s", (*sent)[1])
	}
	if strings.Contains(shown.String(), strings.Repeat("eHh4", 10)) {
		t.Error("/show prints the whole image")
	}
	if err := a.ask("and @p.png"); err != nil || strings.Count((*sent)[2], "data:image") != 2 {
		t.Errorf("not attached: %v", err)
	}
	if err := a.changeModel(t.Context(), "blind"); err != nil {
		t.Fatal(err)
	}
	if err := a.ask("again"); err != nil || strings.Contains((*sent)[3], "data:image") || strings.Contains((*sent)[3], "keep me") {
		t.Error("the new model gets images or the other model's reasoning", err)
	}
	if err := a.addImage(t.Context(), "p.png"); err == nil {
		t.Error("a model that cannot see got an image")
	}
}

func TestLoadToolsOnlyWhenNeeded(t *testing.T) {
	a, sent := newTestAgent(t, true,
		callAnswer("mcp__x__t1", nil),
		callAnswer("load_tools", map[string]string{"names": "mcp__x__t1, mcp__x__t2"}),
		callAnswer("mcp__x__t1", nil), doneAnswer)
	var many []Tool
	for i := range 30 {
		many = append(many, Tool{
			Name: fmt.Sprintf("mcp__x__t%d", i), Description: strings.Repeat("long ", 100), Schema: json.RawMessage(`{"type":"object"}`),
			NeedsApproval: always, Title: func(Args) string { return "" },
			Run: func(context.Context, Args) (string, error) { return "IT RAN", nil },
		})
	}
	before := len(a.tools)
	a.offer(many)
	if len(a.tools) != before+1 {
		t.Fatalf("%d tools were added", len(a.tools)-before)
	}
	if err := a.Run(t.Context(), "go"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains((*sent)[1], "first load") || !strings.Contains((*sent)[3], "IT RAN") || len(a.tools) != before+3 {
		t.Errorf("%d tools, last request %s", len(a.tools), (*sent)[3])
	}
	b, _ := newTestAgent(t, true)
	if b.offer(many[:2]); len(b.tools) != before+2 {
		t.Error("a few tools must be sent directly")
	}
}

func TestFetch(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("OTHER")) }))
	defer other.Close()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte("<html><style>p{}</style><script>var x='<p>no'</script><h1>Title</h1><p>a &lt; b<br>c</p></html>"))
		case "/away":
			http.Redirect(w, r, other.URL, http.StatusFound)
		case "/image":
			w.Write([]byte(onePixel + "\x00"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()
	if text, err := fetch(t.Context(), site.URL); err != nil || !strings.HasSuffix(text, "\n\nTitle\na < b\nc") {
		t.Errorf("%q, %v", text, err)
	}
	for _, address := range []string{site.URL + "/away", site.URL + "/image", site.URL + "/missing", "file:///etc/hosts", "nonsense"} {
		if text, err := fetch(t.Context(), address); err == nil {
			t.Errorf("%s: %q", address, text)
		}
	}
}

func TestTryAgain(t *testing.T) {
	busy := `{"error":{"code":503,"message":"busy"}}`
	a, sent := newTestAgent(t, true, busy, `data: {"choices":[{"delta":{}}]}`, doneAnswer)
	notes := 0
	a.model.Note = func(string) { notes++ }
	if err := a.Run(t.Context(), "go"); err != nil || len(*sent) != 3 || notes != 2 {
		t.Errorf("%v after %d calls, %d notes", err, len(*sent), notes)
	}
	for name, answer := range map[string]string{
		"a wrong key":              `{"error":{"code":401,"message":"no"}}`,
		"text that is shown twice": `data: {"choices":[{"delta":{"content":"Hel"}}]}`,
	} {
		a, sent := newTestAgent(t, true, answer)
		if err := a.Run(t.Context(), "go"); err == nil || len(*sent) != 1 {
			t.Errorf("%s: %v after %d calls", name, err, len(*sent))
		}
	}
}

func TestModelByAPartOfItsName(t *testing.T) {
	a, _ := newTestAgent(t, true)
	a.model.known, a.model.Name = []ModelInfo{{ID: "x/cat-1"}, {ID: "x/cat-1:batch"}, {ID: "x/dog-1"}, {ID: "x/dog-2"}, {ID: "x/dog"}, {ID: "x/dog:tee"}}, "old"
	for _, c := range []struct{ name, want string }{{"dog-", "old"}, {"cat", "x/cat-1"}, {"dog", "x/dog"}, {"x/dog-1", "x/dog-1"}, {"x/dog", "x/dog"}, {"", "x/dog"}} {
		if err := a.changeModel(t.Context(), c.name); err != nil || a.model.Name != c.want {
			t.Errorf("/model %s gives %s, %v", c.name, a.model.Name, err)
		}
	}
	if a.changeModel(t.Context(), "bird") == nil {
		t.Error("there is no bird")
	}
}

func TestOtherModelGetsACleanList(t *testing.T) {
	a, _ := newTestAgent(t, true, doneAnswer, doneAnswer)
	put(t, "p.png", onePixel)
	put(t, "bad.png", "this is text")
	eyes := ModelInfo{ID: "eyes"}
	eyes.Architecture.Input = []string{"image"}
	a.model.known, a.model.Name = []ModelInfo{eyes, {ID: "blind"}}, "eyes"
	dirty := func() bool {
		all, _ := toJSON(a.messages)
		return strings.Contains(string(all), "data:image") || strings.Contains(string(all), `"reasoning`)
	}
	if a.ask("see @p.png and @bad.png") == nil {
		t.Fatal("bad.png is not an image")
	}
	if err := a.ask("hello"); err != nil || strings.Contains(string(a.messages[1]), "data:image") {
		t.Error("the image of the failed request was sent", err)
	}
	a.addImage(t.Context(), "p.png")
	a.addWithImages("look")
	if err := a.ask("again"); err != nil || !dirty() {
		t.Fatal("this test needs an image in the list", err)
	}

	a.model.Name = "blind"
	if _, err := a.resume(1); err != nil || dirty() {
		t.Error("the other model gets the image or the reasoning after /resume", err)
	}
	a.model.Name = "eyes"
	if _, err := a.resume(1); err != nil || !dirty() {
		t.Error("the same model must get everything back", err)
	}
	a.points = []Checkpoint{{messages: a.messages}}
	if err := a.changeModel(t.Context(), "blind"); err != nil {
		t.Fatal(err)
	}
	if a.messages = a.points[0].messages; dirty() {
		t.Error("the other model gets the image or the reasoning after /rewind")
	}
}

func TestRewindAfterUndo(t *testing.T) {
	a, _ := newTestAgent(t, true,
		callAnswer("write", map[string]string{"path": "a", "content": "1"}), doneAnswer,
		doneAnswer,
		callAnswer("write", map[string]string{"path": "b", "content": "1"}), doneAnswer)
	if err := a.newChat(); err != nil {
		t.Fatal(err)
	}
	for i, prompt := range []string{"make a", "only talk", "make b"} {
		if i == 2 {
			if _, err := a.undo(); err != nil { // takes back a
				t.Fatal(err)
			}
		}
		if err := a.ask(prompt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.rewind(2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("b"); err == nil {
		t.Error("the request that made b is gone, but b is still there")
	}
}

func TestUndoWhenHelpersChangeTheSameFile(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "f", "A")
	a := &Agent{}
	one, two := &Agent{parent: a}, &Agent{parent: a}
	for _, step := range []struct {
		helper *Agent
		text   string
	}{{one, "B"}, {two, "C"}} {
		if err := step.helper.change("f", func([]byte) ([]byte, error) { return []byte(step.text), nil }); err != nil {
			t.Fatal(err)
		}
	}
	put(t, "f", "C, formatted")
	one.changedByHook("f")
	for _, want := range []string{"B", "A"} {
		if _, err := a.undo(); err != nil || content("f") != want {
			t.Fatalf("got %q, %v; want %q", content("f"), err, want)
		}
	}
}

func TestMCPServerThatDoesNotRead(t *testing.T) {
	s, err := newMCPServer("x", MCPConfig{Command: "sleep", Args: []string{"30"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := s.call(ctx, "x", map[string]any{"text": strings.Repeat("x", 300_000)}) // more than fits into the pipe
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the call does not end")
	}
}

func TestToolsAsAList(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tools := range []string{"read, write", "[read, write]", "\n  - read\n  - write", "\n- read\n- write"} {
		put(t, "agents/w.md", "---\ndescription: writes\ntools: "+tools+"\nmodel: m\n---\nDo it.\n")
		helpers, err := loadHelpers([]string{"."})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(helpers[0].Tools, "+"); got != "read+write" || helpers[0].Model != "m" {
			t.Errorf("%q gives %q", tools, got)
		}
	}
}
