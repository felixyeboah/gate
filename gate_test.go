package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestStrictConfig(t *testing.T) {
	for name, text := range map[string]string{
		"no checks":               `base = "main"`,
		"misspelled key":          "[checks.a]\nrun = 'true'\nshard = 3",
		"misspelled section":      "[check.a]\nrun = 'true'",
		"empty run":               "[checks.a]\nrun = ' '",
		"shards run everything":   "[checks.a]\nrun = 'pytest'\nshards = 3",
		"files never used":        "[checks.a]\nrun = 'pytest'\nfiles = '*.py'",
		"{files} never set":       "[checks.a]\nrun = 'pytest {files}'",
		"zero shards":             "[checks.a]\nrun = 'x {shard}'\nshards = 0",
		"zero jobs":               "jobs = 0\n[checks.a]\nrun = 'true'",
		"zero timeout":            "[checks.a]\nrun = 'true'\ntimeout = '0s'",
		"empty setup":             "[setup]\nrun = ''\n[checks.a]\nrun = 'true'",
		"unknown merge method":    "[merge]\nmethod = 'fast'\n[checks.a]\nrun = 'true'",
		"check called setup":      "[checks.setup]\nrun = 'true'",
		"postgres minor version":  "[services]\npostgres = '16.1'\n[checks.a]\nrun = 'true'",
		"empty redis version":     "[services]\nredis = ''\n[checks.a]\nrun = 'true'",
		"vague node":              "node = 'lts'\n[checks.a]\nrun = 'true'",
		"empty check bases":       "[checks.a]\nrun = 'true'\nbases = []",
		"unknown method for main": "[merge.into]\nmain = 'fast'\n[checks.a]\nrun = 'true'",
		"empty bases":             "bases = []\n[checks.a]\nrun = 'true'",
		"base outside bases":      "base = 'dev'\nbases = ['main']\n[checks.a]\nrun = 'true'",
	} {
		if _, err := parseConfig(text); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestReadmeExamplesWork(t *testing.T) {
	text, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	examples := regexp.MustCompile("(?s)```toml\n(.*?)```").FindAllStringSubmatch(string(text), -1)
	if len(examples) == 0 {
		t.Fatal("no examples")
	}
	for _, e := range examples {
		if _, err := parseConfig(e[1]); err != nil {
			t.Errorf("%v\n%s", err, e[1])
		}
	}
}

func TestOnlyReportedSuccessPasses(t *testing.T) {
	ok := &step{state: passed}
	if allPassed(nil) || allPassed([]*step{}) {
		t.Error("no steps counted as a pass")
	}
	if !allPassed([]*step{ok}) {
		t.Error("a passed step didn't count")
	}
	for _, s := range []state{unfinished, failed, timedOut, cancelled} {
		if allPassed([]*step{ok, {state: s}}) {
			t.Errorf("state %d counted as a pass", s)
		}
	}
}

func TestSplitLosesNoFile(t *testing.T) {
	for files := 1; files <= 12; files++ {
		for n := 1; n <= 6; n++ {
			var all, got []string
			for i := range files {
				all = append(all, fmt.Sprintf("f%02d", i))
			}
			for _, group := range split(all, n, func(f string) int64 { return int64(f[2]) % 4 }) {
				if len(group) == 0 {
					t.Fatalf("%d files in %d: empty group", files, n)
				}
				got = append(got, group...)
			}
			sort.Strings(got)
			if !reflect.DeepEqual(got, all) {
				t.Fatalf("%d files in %d: got %v", files, n, got)
			}
		}
	}
}

// project is a repo with an origin, and a stand-in for gh that writes down what it was asked.
type project struct {
	t    *testing.T
	dir  string
	home string
	gh   string
}

func newProject(t *testing.T, config string) *project {
	t.Helper()
	top := t.TempDir()
	p := &project{t: t, dir: filepath.Join(top, "work"), home: filepath.Join(top, "home"), gh: filepath.Join(top, "gh.log")}
	origin := filepath.Join(top, "owner", "repo.git")
	bin := filepath.Join(top, "bin")
	os.MkdirAll(bin, 0o755)
	script := "#!/bin/bash\necho \"$*\" >> '" + p.gh + "'\n" + `
case "$*" in
  "pr view 7 "*mergeCommit*) git --git-dir='` + origin + `' rev-parse refs/heads/main ;;
  "pr view 7 "*) cat '` + top + `/pr.json' ;;
  "pr merge 7 "*) bash '` + top + `/merge.sh' ;;
  "pr create "*) echo https://github.com/owner/repo/pull/7 ;;
esac`
	os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("GATE_HOME", p.home)
	for k, v := range map[string]string{"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@t", "GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@t"} {
		t.Setenv(k, v)
	}
	p.sh(top, "git init -q --bare -b main '"+origin+"' && git clone -q '"+origin+"' work 2>/dev/null")
	p.write("gate.toml", config)
	p.sh(p.dir, "git checkout -q -B main && git add . && git commit -qm start && git push -q origin main && git checkout -qb feature")
	return p
}

func (p *project) sh(dir, script string) string {
	p.t.Helper()
	cmd := exec.Command("bash", "-ec", script)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		p.t.Fatalf("%s: %v\n%s", script, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p *project) write(name, text string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(text), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) commit(name, text string) {
	p.t.Helper()
	p.write(name, text)
	p.sh(p.dir, "git add '"+name+"' && git commit -qm change")
}

// moveMain adds a commit to main on GitHub that the feature branch doesn't have.
func (p *project) moveMain(name, text string) {
	p.t.Helper()
	p.sh(p.dir, "git stash -qu 2>/dev/null; git checkout -q main")
	p.commit(name, text)
	p.sh(p.dir, "git push -q origin main && git checkout -q feature")
}

func (p *project) gate(ctx context.Context, args ...string) (int, string) {
	p.t.Helper()
	p.t.Chdir(p.dir)
	var out bytes.Buffer
	code := cli(ctx, args, &out, &out)
	if left, _ := os.ReadDir(filepath.Join(p.home, "runs")); len(left) > 0 {
		p.t.Errorf("left %d run folders behind", len(left))
	}
	return code, out.String()
}

func (p *project) expect(want int, args ...string) string {
	p.t.Helper()
	code, out := p.gate(context.Background(), args...)
	if code != want {
		p.t.Fatalf("gate %v: exit %d, want %d\n%s", args, code, want, out)
	}
	return out
}

func (p *project) asked() string {
	data, _ := os.ReadFile(p.gh)
	os.Remove(p.gh)
	return string(data)
}

func contains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("missing %q in:\n%s", want, text)
	}
}

func TestPassIsPostedAndReused(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'echo ran >> \"$HOME/count\"'")
	t.Setenv("HOME", t.TempDir())
	count := func() int {
		data, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), "count"))
		return strings.Count(string(data), "ran")
	}
	p.expect(0)
	contains(t, p.asked(), "state=success")
	contains(t, p.expect(0), "passed already")
	if count() != 1 {
		t.Fatalf("ran %d times", count())
	}
	p.expect(0, "--fresh")
	if count() != 2 {
		t.Fatal("--fresh didn't run again")
	}
	p.commit("new.txt", "x")
	p.expect(0)
	if count() != 3 {
		t.Fatal("a changed file reused the old pass")
	}
}

func TestFailures(t *testing.T) {
	for name, config := range map[string]string{
		"exit code":       "[checks.a]\nrun = 'echo broken here; exit 3'",
		"hidden by pipe":  "[checks.a]\nrun = 'echo broken here; false | cat'",
		"first of two":    "[checks.a]\nrun = '''\necho broken here\nfalse\ntrue\n'''",
		"one of several":  "[checks.a]\nrun = 'true'\n[checks.b]\nrun = 'echo broken here; false'",
		"crash":           "[checks.a]\nrun = 'echo broken here; kill -SEGV $$'",
		"timeout":         "[checks.a]\nrun = 'echo broken here; sleep 30'\ntimeout = '300ms'",
		"missing command": "[checks.a]\nrun = 'echo broken here; no-such-command'",
		"setup":           "[setup]\nrun = 'echo broken here; false'\n[checks.a]\nrun = 'touch \"$HOME/ran\"'",
		"one shard":       "[checks.a]\nrun = 'echo broken here; test {shard} != 2'\nshards = 3",
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, config)
			t.Setenv("HOME", t.TempDir())
			contains(t, p.expect(1), "broken here")
			contains(t, p.asked(), "state=failure")
			if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), "ran")); err == nil {
				t.Error("checks ran after setup failed")
			}
			p.expect(1) // a failure is never remembered as a pass
		})
	}
}

func TestFailedRerunRemovesOldPass(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'test ! -e \"$HOME/broken\"'")
	t.Setenv("HOME", t.TempDir())
	p.expect(0)
	os.WriteFile(filepath.Join(os.Getenv("HOME"), "broken"), nil, 0o644)
	p.expect(1, "--fresh")
	p.expect(1)
}

func TestNoMatchingFilesIsAnError(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'echo {files}'\nfiles = 'tests/*.py'")
	contains(t, p.expect(2), "matches nothing")
	if strings.Contains(p.asked(), "state=") {
		t.Error("posted a result without testing")
	}
}

func TestSeesOnlyCommittedFilesAndNoSecrets(t *testing.T) {
	p := newProject(t, `[checks.a]
run = '''
test ! -e .env
test ! -e draft.txt
test "$(cat kept.txt)" = committed
test -z "${SECRET_TOKEN:-}"
test -z "$(git remote)"
'''`)
	t.Setenv("SECRET_TOKEN", "x")
	p.commit(".gitignore", ".env\n")
	p.commit("kept.txt", "committed")
	p.write(".env", "DATABASE_URL=production")
	p.write("draft.txt", "x")
	p.write("kept.txt", "edited")
	contains(t, p.expect(0), "not testing 2 uncommitted files")
}

func TestTestsTheMergeNotTheBranch(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'test ! -e mine.txt || test ! -e theirs.txt'")
	p.commit("mine.txt", "x")
	p.expect(0)
	p.moveMain("theirs.txt", "x") // each side passes alone; together they fail
	p.expect(1)
}

func TestBranchOlderThanGateToml(t *testing.T) {
	config := "[merge]\nmethod = 'squash'\n[checks.a]\nrun = 'test ! -e bad.txt'"
	p := newProject(t, config)
	p.sh(p.dir, "git checkout -q main && git rm -q gate.toml && echo x > x.txt && git add . && git commit -qm 'no gate yet' && git push -q origin main && git checkout -q -B feature")
	p.commit("mine.txt", "x")
	contains(t, p.expect(2), "no gate.toml")
	p.moveMain("gate.toml", config)
	p.expect(0)
	p.openPR("")
	p.asked()
	p.expect(0, "merge", "7")
	contains(t, p.asked(), "pr merge 7 -R owner/repo --squash")
	p.sh(p.dir, "git reset -q --hard HEAD~1")
	p.commit("bad.txt", "x")
	p.expect(1)
}

func TestConflictStops(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'true'")
	p.commit("same.txt", "mine")
	p.moveMain("same.txt", "theirs")
	contains(t, p.expect(2), "conflicts with main in same.txt")
}

func alive(pid string) bool { return exec.Command("kill", "-0", pid).Run() == nil }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("gave up waiting for", what)
		}
	}
}

func readPID(file string) string {
	data, _ := os.ReadFile(file)
	return strings.TrimSpace(string(data))
}

func TestNothingKeepsRunning(t *testing.T) {
	background := "sleep 300 & echo $! > \"$HOME/pid\""
	for name, c := range map[string]struct {
		run, extra string
		stop       bool
		code       int
	}{
		"after a pass":    {background, "", false, 0},
		"after a timeout": {background + "; wait", "timeout = '500ms'", false, 1},
		"after Ctrl-C":    {background + "; wait", "", true, 130},
		"ignoring TERM":   {"trap '' TERM; " + background + "; while true; do sleep 1 || true; done", "", true, 130},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "[checks.a]\nrun = '''"+c.run+"'''\n"+c.extra)
			t.Setenv("HOME", t.TempDir())
			pidFile := filepath.Join(os.Getenv("HOME"), "pid")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.stop {
				go func() {
					for readPID(pidFile) == "" {
						time.Sleep(20 * time.Millisecond)
					}
					cancel()
				}()
			}
			code, out := p.gate(ctx)
			if code != c.code {
				t.Fatalf("exit %d, want %d\n%s", code, c.code, out)
			}
			if c.stop && strings.Contains(p.asked(), "state=") {
				t.Error("posted a result for a stopped run")
			}
			pid := readPID(pidFile)
			waitFor(t, "the background process to stop", func() bool { return !alive(pid) })
		})
	}
}

// The real program, killed outright, can't clean up. The next run has to.
func TestNextRunClearsAfterKill(t *testing.T) {
	version := "16"
	if _, err := findPostgres(version); err != nil {
		t.Skip(err)
	}
	bin := filepath.Join(t.TempDir(), "gate")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := newProject(t, "[services]\npostgres = '16'\n[checks.a]\nrun = '''\ntest ! -e \"$HOME/pid\" || exit 0\necho $$ > \"$HOME/pid\"\nsleep 300\n'''")
	t.Setenv("HOME", t.TempDir())
	pidFile := filepath.Join(os.Getenv("HOME"), "pid")
	cmd := exec.Command(bin)
	cmd.Dir = p.dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the check to start", func() bool { return readPID(pidFile) != "" })
	files, _ := filepath.Glob(filepath.Join(p.home, "runs", "*", "postgres", "postmaster.pid"))
	if len(files) != 1 {
		t.Fatal("no Postgres running")
	}
	server, _, _ := strings.Cut(readPID(files[0]), "\n")
	cmd.Process.Signal(syscall.SIGKILL)
	cmd.Wait()
	check := readPID(pidFile)
	if !alive(server) || !alive(check) {
		t.Fatal("expected both to outlive a killed gate")
	}
	p.expect(0)
	waitFor(t, "the old processes to stop", func() bool { return !alive(server) && !alive(check) })
}

func TestEachShardGetsItsOwnPostgres(t *testing.T) {
	bin, err := findPostgres("16")
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("DATABASE_URL", "postgres://production")
	p := newProject(t, `[services]
postgres = "16"
[env]
URL = "postgresql://${PGUSER}@${PGHOST}:${PGPORT}/${PGDATABASE}"
[checks.a]
shards = 3
run = '''
test -z "${DATABASE_URL:-}"
command -v psql
[[ "$PGDATABASE" == *_test ]]
`+bin+`/psql "$URL" -v ON_ERROR_STOP=1 -c "create table only_one_shard_can_make_this (id int)" # {shard}
'''`)
	p.expect(0)
}

func TestEachShardGetsItsOwnRedis(t *testing.T) {
	bin, err := findRedis("8")
	if err != nil {
		t.Skip(err)
	}
	t.Setenv("REDIS_ADDR", "production:6379")
	t.Setenv("HOME", t.TempDir())
	p := newProject(t, `[services]
redis = "8"
[env]
ADDR = "${REDIS_HOST}:${REDIS_PORT}"
[checks.a]
shards = 3
run = '''
test -z "${REDIS_ADDR:-}"
test "$(`+bin+`/redis-cli -u "redis://$ADDR" incr only_one_shard_can_add_this)" = 1 # {shard}
echo "$REDIS_PORT" >> "$HOME/ports"
'''`)
	p.expect(0)
	ports := strings.Fields(readPID(filepath.Join(os.Getenv("HOME"), "ports")))
	if len(ports) != 3 {
		t.Fatalf("ran on %v", ports)
	}
	for _, port := range ports {
		if exec.Command(filepath.Join(bin, "redis-cli"), "-p", port, "ping").Run() == nil {
			t.Errorf("Redis on %s is still running", port)
		}
	}
}

// A release can have the same files as the branch it comes from, so an earlier pass must not count.
func TestRefusesBasesItDoesntCover(t *testing.T) {
	p := newProject(t, "base = 'dev'\nbases = ['dev']\n[checks.a]\nrun = 'true'")
	p.sh(p.dir, "git push -q origin main:dev")
	p.commit("mine.txt", "x")
	p.expect(0)
	p.asked()
	contains(t, p.expect(2, "--base", "main"), "only cover merges into dev, not main")
	p.openPR("")
	contains(t, p.expect(2, "merge", "7"), "only cover merges into dev, not main")
	if asked := p.asked(); strings.Contains(asked, "pr merge") || strings.Contains(asked, "state=") {
		t.Fatalf("went ahead anyway:\n%s", asked)
	}
}

// The files are the same for both branches, so a pass for dev must not count for main.
func TestReleaseNeedsItsOwnChecks(t *testing.T) {
	config := func(browser string) string {
		return "base = 'dev'\n[merge]\nmethod = 'squash'\ninto.main = 'merge'\n[checks.quick]\nrun = 'true'\n[checks.browser]\nbases = ['main']\nrun = '" + browser + "'"
	}
	p := newProject(t, config("false"))
	p.sh(p.dir, "git push -q origin main:dev")
	p.commit("mine.txt", "x")
	contains(t, p.expect(0), "browser      only for main")
	contains(t, p.expect(0), "passed already")
	p.openPR("")
	contains(t, p.expect(1, "merge", "7"), "✗ browser")
	if strings.Contains(p.asked(), "pr merge") {
		t.Fatal("merged a failing release")
	}

	p.commit("gate.toml", config("true"))
	p.expect(0)
	p.openPR("")
	contains(t, p.expect(0, "merge", "7"), "✓ browser")
	contains(t, p.asked(), "pr merge 7 -R owner/repo --merge ")
	contains(t, p.expect(0), "passed already") // a release's pass covers dev
}

func TestNoChecksForABaseIsAnError(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'true'\nbases = ['dev']")
	contains(t, p.expect(2), "no checks for merges into main")
}

func TestJobsRunInOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	check := "[checks.%s]\nrun = 'mkdir \"$HOME/busy\"; echo %s >> \"$HOME/order\"; sleep 0.2; rmdir \"$HOME/busy\"'\n"
	config := "jobs = 1\n"
	for _, name := range []string{"zebra", "apple", "mango"} {
		config += fmt.Sprintf(check, name, name)
	}
	newProject(t, config).expect(0)
	if got := strings.Fields(readPID(filepath.Join(os.Getenv("HOME"), "order"))); !reflect.DeepEqual(got, []string{"zebra", "apple", "mango"}) {
		t.Errorf("ran %v", got)
	}
}

func TestUnknownReferenceIsAnError(t *testing.T) {
	p := newProject(t, "[env]\nURL = 'x://${PGPORT}'\n[checks.a]\nrun = 'true'")
	contains(t, p.expect(2), "${PGPORT}")
}

func TestOneRunAtATime(t *testing.T) {
	s := store{t.TempDir()}
	unlock, err := s.lock(context.Background(), "first", nil)
	if err != nil {
		t.Fatal(err)
	}
	waiting := make(chan string, 1)
	got := make(chan error, 1)
	go func() {
		release, err := s.lock(context.Background(), "second", func(who string) { waiting <- who })
		if err == nil {
			release()
		}
		got <- err
	}()
	if who := <-waiting; who != "first" {
		t.Errorf("waiting for %q", who)
	}
	select {
	case <-got:
		t.Fatal("two runs held the lock")
	case <-time.After(500 * time.Millisecond):
	}
	unlock()
	if err := <-got; err != nil {
		t.Fatal(err)
	}
}

func TestPRPushesOnlyAfterAPass(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'test ! -e bad.txt'")
	p.commit("bad.txt", "x")
	p.expect(1, "pr")
	if p.sh(p.dir, "git ls-remote origin feature") != "" || strings.Contains(p.asked(), "pr create") {
		t.Fatal("pushed or opened a PR after a failure")
	}
	p.sh(p.dir, "git rm -q bad.txt && git commit -qm fix")
	contains(t, p.expect(0, "pr", "--title", "Hello there"), "/pull/7")
	contains(t, p.sh(p.dir, "git ls-remote origin feature"), p.sh(p.dir, "git rev-parse HEAD"))
	contains(t, p.asked(), "pr create -R owner/repo --head feature --base main --title Hello there")
	p.sh(p.dir, "git checkout -q main")
	contains(t, p.expect(2, "pr"), "Make a branch")
}

func (p *project) openPR(change string) {
	p.t.Helper()
	p.sh(p.dir, "git push -q origin feature feature:refs/pull/7/head")
	head := p.sh(p.dir, "git rev-parse feature")
	json := fmt.Sprintf(`{"state":"OPEN","headRefOid":%q,"baseRefName":"main","isDraft":false,"isCrossRepository":false}`, head)
	if change != "" {
		from, to, _ := strings.Cut(change, "=>")
		json = strings.Replace(json, from, to, 1)
	}
	top := filepath.Dir(p.dir)
	os.WriteFile(filepath.Join(top, "pr.json"), []byte(json), 0o644)
	os.WriteFile(filepath.Join(top, "merge.sh"), []byte(`set -e
cd '`+top+`'; rm -rf merging; git clone -q owner/repo.git merging; cd merging
git merge -q --no-ff origin/feature -m merged; `+"${EXTRA_CHANGE:-true}"+`; git push -q origin HEAD:main
sed -i.bak s/OPEN/MERGED/ '`+top+`/pr.json'`), 0o644)
}

func TestMerge(t *testing.T) {
	config := "[merge]\nmethod = 'squash'\n[checks.a]\nrun = 'test ! -e mine.txt || test ! -e theirs.txt'"
	t.Run("passes", func(t *testing.T) {
		p := newProject(t, config)
		p.commit("mine.txt", "x")
		p.openPR("")
		contains(t, p.expect(0, "merge", "7"), "merged as")
		asked := p.asked()
		contains(t, asked, "state=success")
		contains(t, asked, "pr merge 7 -R owner/repo --squash --match-head-commit "+p.sh(p.dir, "git rev-parse feature"))
		if p.sh(p.dir, "git for-each-ref refs/gate") != "" {
			t.Error("left a ref behind")
		}
	})
	t.Run("an old pass doesn't count once main moves", func(t *testing.T) {
		p := newProject(t, config)
		p.commit("mine.txt", "x")
		p.expect(0)
		p.moveMain("theirs.txt", "x")
		p.openPR("")
		p.expect(1, "merge", "7")
		if strings.Contains(p.asked(), "pr merge") {
			t.Fatal("merged a failing PR")
		}
	})
	t.Run("merged, but the reply is lost", func(t *testing.T) {
		p := newProject(t, config)
		p.commit("mine.txt", "x")
		p.openPR("")
		p.sh(filepath.Dir(p.dir), "printf '\\nexit 1' >> merge.sh")
		contains(t, p.expect(0, "merge", "7"), "merged as")
	})
	t.Run("main moves in the last second", func(t *testing.T) {
		p := newProject(t, config)
		p.commit("mine.txt", "x")
		p.openPR("")
		t.Setenv("EXTRA_CHANGE", "git commit -q --allow-empty -m x && echo x > late.txt && git add . && git commit -qm late")
		merge := filepath.Join(filepath.Dir(p.dir), "merge.sh")
		script, _ := os.ReadFile(merge)
		os.WriteFile(merge, []byte(strings.Replace(string(script), "${EXTRA_CHANGE:-true}", `eval "$EXTRA_CHANGE"`, 1)), 0o644)
		contains(t, p.expect(2, "merge", "7"), "wasn't tested")
	})
	for name, change := range map[string]string{
		"closed":  `"OPEN"=>"CLOSED"`,
		"draft":   `"isDraft":false=>"isDraft":true`,
		"fork":    `"isCrossRepository":false=>"isCrossRepository":true`,
		"changed": `"headRefOid":"=>"headRefOid":"0`,
	} {
		t.Run(name+" is refused", func(t *testing.T) {
			p := newProject(t, config)
			p.commit("mine.txt", "x")
			p.openPR(change)
			p.expect(2, "merge", "7")
			if asked := p.asked(); strings.Contains(asked, "pr merge") || strings.Contains(asked, "state=") {
				t.Fatalf("went ahead anyway:\n%s", asked)
			}
		})
	}
	contains(t, newProject(t, config).expect(2, "merge"), "gate merge <number>")
}

func TestOnlyIsNeverAPass(t *testing.T) {
	p := newProject(t, `
[checks.a]
run = "test ! -e bad.txt"
[checks.b]
run = "echo ran >> \"$HOME/b\""
[checks.release]
bases = ["production"]
run = "true"`)
	t.Setenv("HOME", t.TempDir())
	out := p.expect(0, "--only", "release,a")
	contains(t, out, "✓ a")
	contains(t, out, "✓ release") // asked for by name, so it runs whatever the base
	contains(t, out, "but only a, release")
	if readPID(filepath.Join(os.Getenv("HOME"), "b")) != "" {
		t.Error("ran a check nobody asked for")
	}
	if strings.Contains(p.asked(), "state=") {
		t.Error("posted a result for part of the checks")
	}
	contains(t, p.expect(0), "✓ b") // nothing to reuse
	contains(t, p.expect(0), "passed already")
	contains(t, p.expect(0, "--only", "a"), "✓ a") // runs even so
	contains(t, p.expect(0), "passed already")

	contains(t, p.expect(2, "--only", "lint"), `no check called "lint". There's a, b, release`)
	contains(t, p.expect(2, "pr", "--only", "a"), "needs every check")
	contains(t, p.expect(2, "merge", "7", "--only", "a"), "needs every check")
}

func TestFailedOnlyRemovesOldPass(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'test ! -e \"$HOME/broken\"'\n[checks.b]\nrun = 'true'")
	t.Setenv("HOME", t.TempDir())
	p.expect(0)
	os.WriteFile(filepath.Join(os.Getenv("HOME"), "broken"), nil, 0o600)
	p.expect(1, "--only", "a")
	contains(t, p.expect(1), "✗ a")
}

func TestKeepsTheMacAwake(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only on a Mac")
	}
	caffeinate := fmt.Sprintf("/usr/bin/caffeinate -i -w %d", os.Getpid())
	newProject(t, "[checks.a]\nrun = 'ps -Axo command= | grep -xF \""+caffeinate+"\"'").expect(0)
	if out, _ := exec.Command("ps", "-Axo", "command=").Output(); strings.Contains(string(out), caffeinate) {
		t.Error("still keeping it awake")
	}
}

func TestSaysWhatsRunning(t *testing.T) {
	old := progressEvery
	progressEvery = 100 * time.Millisecond
	t.Cleanup(func() { progressEvery = old })
	out := newProject(t, "jobs = 1\n[checks.slow]\nrun = 'sleep 1'\n[checks.next]\nrun = 'true'").expect(0)
	contains(t, out, "slow 1s, 1 waiting\n")
	if strings.Contains(out, clearLine) {
		t.Error("moved the cursor in something that isn't a terminal")
	}
}

// In a terminal the line is cleared before anything else is written, and never left behind.
func TestLiveLineIsCleared(t *testing.T) {
	var out bytes.Buffer
	g := &gate{out: &out, width: func() int { return 24 }}
	steps := []*step{{name: "a-check-with-a-long-name", started: time.Now()}, {name: "quick", started: time.Now()}}
	stop := g.watch(steps)
	waitFor(t, "the line", func() bool { g.mu.Lock(); defer g.mu.Unlock(); return out.Len() > 0 })
	g.mu.Lock()
	steps[0].ended = true
	g.mu.Unlock()
	g.say("  ✓ a-check")
	stop()
	got := out.String()
	contains(t, got, clearLine+"  … 1s  a-check-with")
	contains(t, got, clearLine+"  ✓ a-check\n"+clearLine+"  … 1s  quick 1s") // the finished one is gone
	if !strings.HasSuffix(got, clearLine) {
		t.Errorf("left the line behind: %q", got)
	}
	for _, line := range strings.FieldsFunc(got, func(r rune) bool { return r == '\n' || r == '\r' }) {
		if n := len([]rune(strings.TrimPrefix(line, "\033[K"))); n >= 24 {
			t.Errorf("%d characters would wrap: %q", n, line)
		}
	}
}

func TestOtherWorkLeavesOutGatesOwn(t *testing.T) {
	groups := map[int]bool{}
	first := `
  1     0     1   0.0 /sbin/launchd
 50     1    50  10.0 -zsh
100    50    50  90.0 gate
101   100   101 100.0 /bin/bash
102   101   101 100.0 node
103   102   103 100.0 /opt/homebrew/bin/node
200     1   200  80.0 /Applications/Some App.app/Contents/MacOS/Some App
201    50    50  40.0 node`
	want := map[string]float64{"launchd": 0, "-zsh": 0.025, "Some App": 0.2, "node": 0.1}
	if got := otherWork(first, 100, groups, 4); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// 101 and 102 have ended, which hands their children to launchd.
	later := `
100    50    50  90.0 gate
103     1   103 100.0 node
104     1   101 100.0 node
105   104   105 100.0 node
201    50    50  40.0 node
not a process`
	if got, want := otherWork(later, 100, groups, 4), map[string]float64{"node": 0.1}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestReadsRealProcesses(t *testing.T) {
	list := listProcesses()
	for line := range strings.Lines(list) {
		if p, ok := parseProcess(line); ok && p.pid == os.Getpid() {
			return
		}
	}
	t.Errorf("this test isn't in:\n%s", list)
}

func TestSaysWhenOtherWorkWasHeavy(t *testing.T) {
	oldEvery, oldList := loadEvery, listProcesses
	t.Cleanup(func() { loadEvery, listProcesses = oldEvery, oldList })
	loadEvery = 50 * time.Millisecond
	busy := func(share float64) {
		cpu := share * 100 * float64(runtime.NumCPU())
		listProcesses = func() string {
			return fmt.Sprintf("1 0 1 %.1f /usr/bin/compile\n2 0 2 %.1f node\n3 0 3 0.1 idle\n", cpu*3/4, cpu/4)
		}
	}
	const warning = "other work was using"
	p := newProject(t, "[checks.a]\nrun = 'sleep 0.5; test ! -e broken'")

	busy(0.6)
	if out := p.expect(0); strings.Contains(out, warning) {
		t.Errorf("warned about a pass:\n%s", out)
	}
	p.commit("broken", "")
	contains(t, p.expect(1), "\n"+warning+" 60% of this machine's processor, most of all compile and node. ")
	busy(0.2)
	if out := p.expect(1); strings.Contains(out, warning) {
		t.Errorf("warned about light work:\n%s", out)
	}
}

// Only what was going on during the check that failed counts.
func TestOverloadLooksAtTheFailedCheck(t *testing.T) {
	start := time.Now()
	samples := []sample{
		{start.Add(1 * time.Second), map[string]float64{"node": 0.9}},
		{start.Add(11 * time.Second), map[string]float64{"node": 0.1}},
	}
	early := &step{started: start, took: 5 * time.Second, state: passed}
	late := &step{started: start.Add(10 * time.Second), took: 5 * time.Second, state: failed}
	never := &step{state: unfinished}
	if got := overload([]*step{early, late, never}, samples); got != "" {
		t.Errorf("blamed another check's load: %s", got)
	}
	early.state = timedOut
	contains(t, overload([]*step{early, late, never}, samples), "90%")
}

// The same with real processes: a check's child counts as gate's even after its own parent ended.
func TestOrphansOfACheckAreGatesOwn(t *testing.T) {
	dir := t.TempDir()
	const name = "gate-test-orphan"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		execute(ctx, job{
			run: "cd /; ln -s /bin/sleep $TMPDIR/" + name + "; ($TMPDIR/" + name + " 60 &); sleep 60",
			dir: dir, env: checkEnv(dir), log: filepath.Join(dir, "log"), timeout: time.Minute, runDir: dir,
		})
	}()
	defer func() { cancel(); <-done }()
	var list string
	waitFor(t, "an orphan", func() bool {
		list = listProcesses()
		for line := range strings.Lines(list) {
			if p, ok := parseProcess(line); ok && p.name == name && p.parent == 1 {
				return true
			}
		}
		return false
	})
	for program := range otherWork(list, os.Getpid(), map[int]bool{}, 1) {
		if program == name {
			t.Error("counted a check's own process as other work")
		}
	}
}
