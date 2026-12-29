package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// server is a service that only this run uses.
type server struct {
	cmd  *exec.Cmd
	quit syscall.Signal
	done chan struct{}
}

func startServer(ctx context.Context, name, runDir, logFile string, env map[string]string, quit syscall.Signal,
	ready func(pid int) bool, args ...string) (*server, error) {
	log, err := os.Create(logFile)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	s := &server{quit: quit, done: make(chan struct{})}
	if s.cmd, err = start(runDir, runDir, env, log, args...); err != nil {
		return nil, err
	}
	go func() { s.cmd.Wait(); close(s.done) }()
	deadline := time.After(30 * time.Second)
	for !ready(s.cmd.Process.Pid) {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-s.done:
			err = fmt.Errorf("%s stopped while starting (log: %s)", name, logFile)
		case <-deadline:
			err = fmt.Errorf("%s didn't start in 30s (log: %s)", name, logFile)
		case <-time.After(20 * time.Millisecond):
			continue
		}
		s.stop()
		return nil, err
	}
	return s, nil
}

// stop asks first, then insists.
func (s *server) stop() {
	for _, sig := range []syscall.Signal{s.quit, syscall.SIGQUIT, syscall.SIGKILL} {
		s.cmd.Process.Signal(sig)
		select {
		case <-s.done:
			return
		case <-time.After(stopGrace):
		}
	}
	<-s.done
}

func freePort() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port), nil
}
