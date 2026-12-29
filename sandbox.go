package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Sandbox limits what the agent can reach, also when you said yes to a command.
// The operating system does the hard part: sandbox-exec on macOS, bwrap on Linux.
//
//   - bash can write only in the project and the temporary folder
//   - bash has no network, unless Network is true
//   - bash cannot read your keys and passwords
//   - the file tools work only in the project
//
// Hooks and MCP servers are your own programs, so they run outside of it.
type Sandbox struct {
	Enabled bool `json:"enabled"`
	Network bool `json:"network"`
}

// Files that nobody needs for coding and that must not leave your computer.
var secrets = []string{
	".ssh", ".aws", ".gnupg", ".kube", ".docker", ".netrc", ".config/gh", ".config/gcloud",
	".tinycode/settings.json", ".tinycode/sessions", "Library/Keychains",
}

// Files in the project that run code later, outside of the sandbox. The last four
// tell git where else to look for hooks and settings.
var protected = []string{
	".tinycode", ".git/hooks", ".git/config",
	".git/config.worktree", ".git/commondir", ".git/modules", ".git/worktrees",
}

// On Linux a program can also talk to these without a network, and they start
// programs outside of the sandbox.
var linuxSockets = []string{"/run/user", "/run/dbus", "/run/docker.sock", "/run/podman"}

// On macOS the last rule that fits wins.
const macRules = `(version 1)
(allow default)
(deny file-write*)
(allow file-write* (subpath (param "PROJECT")) (subpath (param "TEMP")) (subpath "/private/tmp") (subpath "/dev"))
(deny user-preference-write)
(deny lsopen)
(deny appleevent-send)
(deny mach-lookup (global-name "com.apple.SecurityServer") (global-name "com.apple.securityd.xpc"))
`

// wrap puts the sandbox program in front of a command.
func (s Sandbox) wrap(argv ...string) ([]string, error) {
	if !s.Enabled {
		return argv, nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	// The rules work on real paths, and /tmp on macOS is a link.
	if wd, err = realPath(wd); err != nil {
		return nil, err
	}
	temp, err := realPath(os.TempDir())
	if err != nil {
		return nil, err
	}
	var noRead, noWrite []string
	for _, name := range secrets {
		if path, err := realPath(filepath.Join(home, name)); err == nil {
			noRead = append(noRead, path)
		}
	}
	for _, name := range protected {
		noWrite = append(noWrite, filepath.Join(wd, name))
	}
	// Go keeps its build files in your home folder, where writing is not allowed.
	argv = append([]string{"env", "GOCACHE=" + filepath.Join(temp, "tinycode-go-build")}, argv...)

	if runtime.GOOS == "darwin" {
		return append(s.mac(wd, temp, noRead, noWrite), argv...), nil
	}
	return append(s.linux(wd, temp, noRead, noWrite), argv...), nil
}

func (s Sandbox) mac(wd, temp string, noRead, noWrite []string) []string {
	rules := macRules
	params := []string{"-D", "PROJECT=" + wd, "-D", "TEMP=" + temp}
	if !s.Network {
		rules += "(deny network*)\n"
	}
	deny := func(what string, paths []string) {
		for _, path := range paths {
			name := fmt.Sprintf("P%d", len(params))
			rules += fmt.Sprintf("(deny %s (subpath (param %q)))\n", what, name)
			params = append(params, "-D", name+"="+path)
		}
	}
	deny("file-write*", noWrite)
	// Without this, a command could rename .git and put another one in its place.
	rules += `(deny file-write* (literal (param "GIT")))` + "\n"
	params = append(params, "-D", "GIT="+filepath.Join(wd, ".git"))
	deny("file-read* file-write*", noRead)
	return append(append([]string{"sandbox-exec"}, params...), "-p", rules)
}

func (s Sandbox) linux(wd, temp string, noRead, noWrite []string) []string {
	args := []string{
		"bwrap", "--die-with-parent", "--new-session", "--unshare-pid",
		"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc",
		"--bind", temp, temp, "--bind", wd, wd, "--chdir", wd,
		// A folder that is mounted cannot be renamed, so nobody can put another .git in its place.
		"--bind-try", filepath.Join(wd, ".git"), filepath.Join(wd, ".git"),
	}
	if !s.Network {
		args = append(args, "--unshare-net")
		noRead = append(noRead, linuxSockets...)
	}
	for _, path := range noWrite {
		args = append(args, "--ro-bind-try", path, path) // it can protect only what exists already
	}
	for _, path := range noRead {
		if info, err := os.Stat(path); err != nil {
			continue
		} else if info.IsDir() {
			args = append(args, "--tmpfs", path)
		} else {
			args = append(args, "--ro-bind", "/dev/null", path)
		}
	}
	return args
}

// readFile and writeFile are for the file tools. With the sandbox on, a small
// program opens the file, so the same wall is around it. Checking the path is not
// enough: right after the check, a command in the background could put a link there.
func (s Sandbox) readFile(path string) ([]byte, error) {
	if !s.Enabled {
		return os.ReadFile(path)
	}
	if _, err := os.Stat(path); err != nil {
		return nil, err // clearer than the message of cat
	}
	return s.run(nil, "cat", "--", path)
}

func (s Sandbox) writeFile(path string, data []byte) error {
	if !s.Enabled {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, data, 0o644) // an existing file keeps its permissions
	}
	_, err := s.run(data, "bash", "-c", `mkdir -p -- "$1" && cat > "$2"`, "bash", filepath.Dir(path), path)
	return err
}

// readForSearch is faster, because search reads many files. Go itself refuses
// links that lead out of the project here, but it does not know our other rules.
func (s Sandbox) readForSearch(path string) ([]byte, error) {
	if !s.Enabled {
		return os.ReadFile(path)
	}
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	local := path
	if filepath.IsAbs(path) {
		if local, err = filepath.Rel(wd, path); err != nil {
			return nil, err
		}
	}
	if !filepath.IsLocal(local) {
		return s.readFile(path) // the folder with your skills
	}
	project, err := os.OpenRoot(wd)
	if err != nil {
		return nil, err
	}
	defer project.Close()
	return project.ReadFile(local)
}

func (s Sandbox) run(input []byte, argv ...string) ([]byte, error) {
	argv, err := s.wrap(argv...)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	var failed *exec.ExitError
	if errors.As(err, &failed) && len(failed.Stderr) > 0 {
		err = errors.New(strings.TrimSpace(string(failed.Stderr)))
	}
	return out, err
}

// check refuses file tools that want to leave the project, with a clear message.
// The sandbox alone would let them read other files, as it does for bash.
func (s Sandbox) check(tool string, args Args) error {
	if !s.Enabled {
		return nil
	}
	path := args["path"]
	switch tool {
	case "search":
		if path == "" {
			return nil
		}
		fallthrough
	case "read", "look":
		folders, err := tinycodeFolders()
		if err != nil {
			return err
		}
		if insideWorkdir(path) || inside(path, filepath.Join(folders[0], "skills")) {
			return nil
		}
	case "write", "edit":
		for _, name := range protected {
			if inside(path, name) {
				return fmt.Errorf("the sandbox does not allow changes in %s", name)
			}
		}
		if insideWorkdir(path) {
			return nil
		}
	case "fetch", "websearch":
		if !s.Network {
			return errors.New("the sandbox has no network")
		}
		return nil
	default:
		return nil
	}
	return errors.New("the sandbox allows only files in the project")
}

// ready reports at the start whether the sandbox can work. Without it, nothing runs.
func (s Sandbox) ready() error {
	if !s.Enabled {
		return nil
	}
	program := map[string]string{"darwin": "sandbox-exec", "linux": "bwrap"}[runtime.GOOS]
	if program == "" {
		return errors.New("the sandbox works only on macOS and Linux")
	}
	if _, err := exec.LookPath(program); err != nil {
		return fmt.Errorf("the sandbox needs the program %s: %w", program, err)
	}
	return nil
}
