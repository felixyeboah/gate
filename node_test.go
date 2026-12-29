package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func fakeNode(t *testing.T, dir, version string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "node"), []byte("#!/bin/bash\necho v"+version), 0o755); err != nil {
		t.Fatal(err)
	}
}

// The versions are made up so that no real Node on this machine can fit.
func TestRunsWithTheNodeTheRepoAsksFor(t *testing.T) {
	config := `[setup]
run = 'node --version > setup.txt'
[checks.a]
run = 'test "$(node --version) $(cat setup.txt)" = "v%s v%s"'`
	for _, c := range []struct{ file, want, get string }{
		{".node-version", "904", "904.10.0"},
		{".nvmrc", "v904.9", "904.9.1"},
		{".node-version", "904.2.0\n", "904.2.0"},
		{"gate.toml", "904.9", "904.9.1"},
	} {
		t.Run(c.want, func(t *testing.T) {
			p := newProject(t, fmt.Sprintf(config, c.get, c.get))
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("NVM_DIR", "")
			for _, v := range []string{"90.0.0", "904.2.0", "904.9.1", "904.10.0", "905.0.0"} {
				fakeNode(t, filepath.Join(home, ".nvm/versions/node/v"+v+"/bin"), v)
			}
			fakeNode(t, filepath.Join(home, "first"), "905.0.0")
			t.Setenv("PATH", filepath.Join(home, "first")+":"+os.Getenv("PATH"))
			if c.file == "gate.toml" {
				p.commit(c.file, fmt.Sprintf("node = %q\n"+config, c.want, c.get, c.get))
			} else {
				p.commit(c.file, c.want)
			}
			contains(t, p.expect(0), "node "+c.get)
		})
	}
}

func TestMissingOrVagueNodeIsAnError(t *testing.T) {
	for want, message := range map[string]string{"907": "Node 907 isn't installed", "lts/*": "gate needs a number", "": "gate needs a number"} {
		p := newProject(t, "[checks.a]\nrun = 'true'")
		p.commit(".nvmrc", want+"\n")
		contains(t, p.expect(2), message)
	}
}

func TestTwoNodeVersionsIsAnError(t *testing.T) {
	p := newProject(t, "node = '24'\n[checks.a]\nrun = 'true'")
	p.commit(".nvmrc", "22\n")
	contains(t, p.expect(2), "both set the Node version")
}

func TestChecksAndShardsDontShareAFolder(t *testing.T) {
	p := newProject(t, `[setup]
run = 'echo ready > prepared.txt; ln -s prepared.txt link.txt'
[checks.a]
run = 'grep -q ready link.txt; echo a > prepared.txt; echo a > mine.txt; sleep 1; test "$(cat prepared.txt mine.txt | sort -u)" = a'
[checks.b]
run = 'grep -q ready link.txt; echo b > prepared.txt; echo b > mine.txt; sleep 1; test "$(cat prepared.txt mine.txt | sort -u)" = b'
[checks.d]
shards = 2
run = 'echo {shard} > mine.txt; sleep 1; test "$(cat mine.txt)" = {shard}'
[checks.c]
run = 'sleep 1; test ! -e mine.txt; grep -q ready prepared.txt; git status --porcelain | grep -q prepared.txt'`)
	p.expect(0)
}
