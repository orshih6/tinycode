package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// A job is a command that goes on in the background, for example a web server.
// bash with background=true starts it, and the job tool looks at its output.
type Job struct {
	command string
	cmd     *exec.Cmd
	output  *lastBytes
	done    chan struct{}
	err     error // set before done is closed
}

// Jobs are shared by the main agent and its sub-agents.
type Jobs struct {
	mu   sync.Mutex
	list []*Job
}

const jobOutput = 10_000 // bytes; only the end of the output is kept

// start runs a command and does not wait for its end, only a moment for early errors.
func (j *Jobs) start(command string, argv []string) (string, error) {
	job := &Job{command: command, output: &lastBytes{limit: jobOutput}, done: make(chan struct{})}
	job.cmd = exec.Command(argv[0], argv[1:]...)
	job.cmd.Stdout, job.cmd.Stderr = job.output, job.output
	job.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C does not stop it
	job.cmd.WaitDelay = time.Second
	if err := job.cmd.Start(); err != nil {
		return "", err
	}
	go func() {
		job.err = job.cmd.Wait()
		close(job.done)
	}()
	j.mu.Lock()
	j.list = append(j.list, job)
	id := len(j.list)
	j.mu.Unlock()

	select {
	case <-job.done:
	case <-time.After(time.Second):
	}
	return fmt.Sprintf("job %d %s", id, job), nil
}

// look returns the state and the output of a job, and stops it first if stop is true.
func (j *Jobs) look(id string, stop bool) (string, error) {
	j.mu.Lock()
	n, _ := strconv.Atoi(id)
	if n < 1 || n > len(j.list) {
		j.mu.Unlock()
		return "", errors.New("there is no such job")
	}
	job := j.list[n-1]
	j.mu.Unlock()
	if stop {
		job.stop()
	}
	return fmt.Sprintf("job %d %s", n, job), nil
}

func (j *Job) String() string {
	state := "is running"
	select {
	case <-j.done:
		state = "has ended"
		if j.err != nil {
			state += " (" + j.err.Error() + ")"
		}
	default:
	}
	output := j.output.String()
	if output == "" {
		output = "(no output yet)"
	}
	return state + "\n" + output
}

func (j *Job) stop() {
	select {
	case <-j.done:
		return // the process number may already belong to another program
	default:
	}
	_ = syscall.Kill(-j.cmd.Process.Pid, syscall.SIGKILL) // the whole group
	<-j.done
}

// stopAll runs when tinycode ends, so that no server stays behind.
func (j *Jobs) stopAll() {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, job := range j.list {
		job.stop()
	}
}

func (a *Agent) listJobs() error {
	a.jobs.mu.Lock()
	defer a.jobs.mu.Unlock()
	if len(a.jobs.list) == 0 {
		return errors.New("there are no commands in the background")
	}
	for i, job := range a.jobs.list {
		a.screen.Print(fmt.Sprintf("%d  %s\n%s", i+1, job.command, collapse(job.String(), "")))
	}
	return nil
}

func jobTool(a *Agent) Tool {
	return Tool{
		Name:        "job",
		Description: "Look at a command that you started with background=true: whether it still runs, and the end of its output.",
		Params: []Param{
			{Name: "id", Description: "Number of the job", Number: true},
			{Name: "stop", Description: "true stops the job", Optional: true},
		},
		NeedsApproval: never,
		Run: func(_ context.Context, args Args) (string, error) {
			return a.jobs.look(args["id"], args["stop"] == "true")
		},
		Title: func(args Args) string {
			if args["stop"] == "true" {
				return args["id"] + " (stop)"
			}
			return args["id"]
		},
	}
}
