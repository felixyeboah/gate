package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

type postgres struct {
	*server
	bin  string
	port string
}

func findPostgres(version string) (string, error) {
	for _, dir := range []string{
		os.Getenv("GATE_POSTGRES_BIN"),
		"/opt/homebrew/opt/postgresql@" + version + "/bin",
		"/usr/local/opt/postgresql@" + version + "/bin",
		"/Applications/Postgres.app/Contents/Versions/" + version + "/bin",
		"/usr/lib/postgresql/" + version + "/bin",
	} {
		if dir == "" {
			continue
		}
		out, err := exec.Command(filepath.Join(dir, "postgres"), "--version").Output()
		if err == nil && strings.Contains(string(out), " "+version+".") {
			return dir, nil
		}
	}
	return "", fmt.Errorf("Postgres %s isn't installed: brew install postgresql@%s", version, version)
}

// startPostgres makes a new, empty server that only this run uses and only this machine can reach.
func startPostgres(ctx context.Context, version, runDir, logDir string) (*postgres, error) {
	bin, err := findPostgres(version)
	if err != nil {
		return nil, err
	}
	data := filepath.Join(runDir, "postgres")
	initdb := exec.CommandContext(ctx, filepath.Join(bin, "initdb"),
		"-D", data, "-U", "postgres", "-A", "trust", "-E", "UTF8", "--locale=en_US.UTF-8", "--no-sync")
	initdb.Env = envList(postgresEnv())
	if out, err := initdb.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("creating the database: %w\n%s", err, out)
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	// Losing this data in a crash doesn't matter, so skip waiting for the disk.
	args := []string{filepath.Join(bin, "postgres"), "-D", data, "-p", port}
	for _, s := range []string{
		"listen_addresses=127.0.0.1", "unix_socket_directories=", "max_connections=300",
		"fsync=off", "synchronous_commit=off", "full_page_writes=off",
	} {
		args = append(args, "-c", s)
	}
	// SIGTERM would wait for open connections to close.
	srv, err := startServer(ctx, "Postgres", runDir, filepath.Join(logDir, "postgres.log"), postgresEnv(), syscall.SIGINT, func(int) bool {
		return exec.Command(filepath.Join(bin, "pg_isready"), "-q", "-h", "127.0.0.1", "-p", port).Run() == nil
	}, args...)
	if err != nil {
		return nil, err
	}
	return &postgres{server: srv, bin: bin, port: port}, nil
}

func (p *postgres) createDatabase(ctx context.Context, name string) error {
	cmd := exec.CommandContext(ctx, filepath.Join(p.bin, "createdb"), "-h", "127.0.0.1", "-p", p.port, "-U", "postgres", name)
	cmd.Env = envList(postgresEnv())
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("creating database %s: %w\n%s", name, err, out)
	}
	return nil
}

func (p *postgres) env(database string) map[string]string {
	return map[string]string{"PGHOST": "127.0.0.1", "PGPORT": p.port, "PGUSER": "postgres", "PGDATABASE": database}
}

// postgresEnv leaves out any PG* variable from the shell, which could point these tools elsewhere.
func postgresEnv() map[string]string {
	env := checkEnv(os.TempDir())
	env["LC_ALL"] = "en_US.UTF-8"
	return env
}
