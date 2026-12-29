package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type redis struct {
	*server
	port string
}

func findRedis(version string) (string, error) {
	var found []string
	for _, pattern := range []string{"/opt/homebrew/opt/redis*/bin", "/usr/local/opt/redis*/bin", "/usr/bin"} {
		dirs, _ := filepath.Glob(pattern)
		found = append(found, dirs...)
	}
	for _, dir := range append([]string{os.Getenv("GATE_REDIS_BIN")}, found...) {
		if dir == "" {
			continue
		}
		out, err := exec.Command(filepath.Join(dir, "redis-server"), "--version").Output()
		if err == nil && strings.Contains(string(out), " v="+version+".") {
			return dir, nil
		}
	}
	return "", fmt.Errorf("Redis %s isn't installed. See: brew search redis", version)
}

// startRedis gives one check or shard an empty server. Each gets its own, because code that uses
// Redis rarely lets you choose a database number, and one flush would empty it for all of them.
func startRedis(ctx context.Context, version, runDir, logDir string, n int) (*redis, error) {
	bin, err := findRedis(version)
	if err != nil {
		return nil, err
	}
	data := filepath.Join(runDir, "redis"+strconv.Itoa(n))
	if err := os.Mkdir(data, 0o700); err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	srv, err := startServer(ctx, "Redis", runDir, filepath.Join(logDir, "redis-"+strconv.Itoa(n)+".log"), checkEnv(data), syscall.SIGTERM, func(pid int) bool {
		// Ask who answers: a test must never empty a Redis that isn't ours.
		out, err := exec.Command(filepath.Join(bin, "redis-cli"), "-h", "127.0.0.1", "-p", port, "info", "server").Output()
		return err == nil && strings.Contains(string(out), "process_id:"+strconv.Itoa(pid)+"\r\n")
	}, filepath.Join(bin, "redis-server"), "--bind", "127.0.0.1", "--port", port, "--dir", data, "--save", "", "--appendonly", "no")
	if err != nil {
		return nil, err
	}
	return &redis{server: srv, port: port}, nil
}
