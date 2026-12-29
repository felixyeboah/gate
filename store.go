package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Bump when a change to gate means an old pass no longer counts.
const passVersion = "v2"

const keepLogs = 14 * 24 * time.Hour

type store struct{ dir string }

type pass struct {
	Head    string    `json:"head"`
	Base    string    `json:"base"`
	At      time.Time `json:"at"`
	Took    string    `json:"took"`
	Checked []string  `json:"checked"`
}

func openStore() (store, error) {
	dir := os.Getenv("GATE_HOME")
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return store{}, err
		}
		dir = filepath.Join(cache, "gate")
	}
	s := store{dir}
	for _, d := range []string{s.runs(), filepath.Join(dir, "logs")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return store{}, err
		}
	}
	return s, nil
}

func (s store) runs() string { return filepath.Join(s.dir, "runs") }

func (s store) passFile(slug, tree string) string {
	return filepath.Join(s.dir, "passes", passVersion, slug, tree+".json")
}

func (s store) findPass(slug, tree string) (pass, bool) {
	var p pass
	data, err := os.ReadFile(s.passFile(slug, tree))
	if err != nil || json.Unmarshal(data, &p) != nil || p.Head == "" {
		return pass{}, false
	}
	return p, true
}

func (s store) savePass(slug, tree string, p pass) error {
	file := s.passFile(slug, tree)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(file+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

func (s store) dropPass(slug, tree string) error {
	err := os.Remove(s.passFile(slug, tree))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s store) newLogDir(slug string, t target) (string, error) {
	parent := filepath.Join(s.dir, "logs", slug)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", err
	}
	return os.MkdirTemp(parent, time.Now().Format("0102-150405-")+short(t.head)+"-")
}

func (s store) pruneLogs() {
	dirs, _ := filepath.Glob(filepath.Join(s.dir, "logs", "*", "*", "*"))
	for _, dir := range dirs {
		if info, err := os.Stat(dir); err == nil && time.Since(info.ModTime()) > keepLogs {
			os.RemoveAll(dir)
		}
	}
}

// lock lets one run at a time use the machine. The system drops it if gate dies.
func (s store) lock(ctx context.Context, holder string, waiting func(string)) (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	for told := false; ; {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("lock: %w", err)
		}
		if !told {
			now, _ := os.ReadFile(f.Name())
			waiting(strings.TrimSpace(string(now)))
			told = true
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	f.Truncate(0)
	f.WriteAt([]byte(holder+"\n"), 0)
	return func() { f.Close() }, nil
}
