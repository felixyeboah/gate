package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The zero value is unfinished, so anything that never reported back can't count as a pass.
type state int

const (
	unfinished state = iota
	passed
	failed
	timedOut
	cancelled
)

const stopGrace = 5 * time.Second

// Only these reach a check. Secrets in the shell and .env files don't.
var inheritedEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG"}

func checkEnv(tmp string) map[string]string {
	env := map[string]string{"CI": "true", "GATE": "true", "TMPDIR": tmp, "LANG": "en_US.UTF-8"}
	for _, k := range inheritedEnv {
		if v := os.Getenv(k); v != "" {
			env[k] = v
		}
	}
	return env
}

func envList(env map[string]string) []string {
	list := make([]string, 0, len(env))
	for k, v := range env {
		list = append(list, k+"="+v)
	}
	return list
}

type job struct {
	run     string
	dir     string
	copyOf  string // if set, dir is made as a copy of this first
	env     map[string]string
	log     string
	timeout time.Duration
	runDir  string
}

// execute runs one command in its own process group and leaves nothing of that group behind.
func execute(ctx context.Context, j job) (state, string) {
	if ctx.Err() != nil {
		return cancelled, ""
	}
	if j.copyOf != "" {
		if err := copyTree(ctx, j.copyOf, j.dir); ctx.Err() != nil {
			return cancelled, ""
		} else if err != nil {
			return failed, err.Error()
		}
	}
	// A plain file, not a pipe: a leftover child holding a pipe open would hang Wait.
	log, err := os.Create(j.log)
	if err != nil {
		return failed, err.Error()
	}
	defer log.Close()

	cmd, err := start(j.runDir, j.dir, j.env, log, "/bin/bash", "-euo", "pipefail", "-c", j.run)
	if err != nil {
		return failed, err.Error()
	}
	pgid := cmd.Process.Pid
	defer syscall.Kill(-pgid, syscall.SIGKILL)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(j.timeout)
	defer timer.Stop()

	stopped := unfinished
	select {
	case err := <-done:
		return outcome(err)
	case <-ctx.Done():
		stopped = cancelled
	case <-timer.C:
		stopped = timedOut
	}
	syscall.Kill(-pgid, syscall.SIGTERM)
	select {
	case <-done:
	case <-time.After(stopGrace):
		syscall.Kill(-pgid, syscall.SIGKILL)
		<-done
	}
	if stopped == timedOut {
		return timedOut, "no result after " + j.timeout.String()
	}
	return cancelled, ""
}

func outcome(err error) (state, string) {
	if err == nil {
		return passed, ""
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return failed, exit.String()
	}
	return failed, err.Error()
}

// start launches a command as the leader of a new process group. The command waits on a pipe until
// it has been noted, and exits if gate dies first, so there's never a process nobody knows about.
func start(runDir, dir string, env map[string]string, log *os.File, args ...string) (*exec.Cmd, error) {
	hold, release, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer hold.Close()
	defer release.Close()
	cmd := exec.Command("/bin/bash", append([]string{"-c", `read -r <&3 && exec 3<&- && exec "$@"`, "gate"}, args...)...)
	cmd.Dir, cmd.Env = dir, envList(env)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.ExtraFiles = []*os.File{hold}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	err = remember(runDir, cmd.Process.Pid)
	if err == nil {
		_, err = release.WriteString("go\n")
	}
	if err != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		cmd.Wait()
		return nil, err
	}
	return cmd, nil
}

// remember notes a process so the next run can stop it if gate itself is killed.
// The start time guards against killing a stranger that was given the same id.
func remember(runDir string, pid int) error {
	started := startTime(pid)
	if started == "" {
		return errors.New("can't read when the process started")
	}
	return os.WriteFile(filepath.Join(runDir, "process-"+strconv.Itoa(pid)), []byte(started), 0o600)
}

func startTime(pid int) string {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// sweep clears runs whose gate was killed. The caller holds the lock, so none is still in use.
func sweep(runsDir string) error {
	runs, err := os.ReadDir(runsDir)
	if err != nil {
		return err
	}
	for _, run := range runs {
		dir := filepath.Join(runsDir, run.Name())
		notes, _ := filepath.Glob(filepath.Join(dir, "process-*"))
		for _, note := range notes {
			pid, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(note), "process-"))
			started, readErr := os.ReadFile(note)
			if err != nil || readErr != nil || pid < 2 || len(started) == 0 {
				continue
			}
			if startTime(pid) == string(started) {
				syscall.Kill(-pid, syscall.SIGKILL)
			}
		}
		if err := removeAll(dir); err != nil {
			return fmt.Errorf("clearing an interrupted run: %w", err)
		}
	}
	return nil
}

// removeAll copes with the read-only folders some package managers leave, and with a process
// that was still writing as it was stopped.
func removeAll(dir string) error {
	err := os.RemoveAll(dir)
	for i := 0; err != nil && i < 10; i++ {
		filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
			if d != nil && d.IsDir() {
				os.Chmod(p, 0o700)
			}
			return nil
		})
		time.Sleep(100 * time.Millisecond)
		err = os.RemoveAll(dir)
	}
	return err
}
