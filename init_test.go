package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func files(t *testing.T, all map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range all {
		os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// wrote is the config init would write for these files.
func wrote(t *testing.T, all map[string]string) string {
	t.Helper()
	root := files(t, all)
	flows, err := readWorkflows(root)
	if err != nil {
		t.Fatal(err)
	}
	f, err := inspect(root)
	if err != nil {
		t.Fatal(err)
	}
	f.addWorkflows(root, flows)
	text := f.toml()
	if _, err := parseConfig(text); err != nil {
		t.Errorf("%v\n%s", err, text)
	}
	return text
}

func TestInitReadsTheRepo(t *testing.T) {
	const scripts = `{"scripts": {"test": "vitest", "lint": "eslint .", "type-check": "tsc", "dev": "vite"}}`
	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"pnpm": {map[string]string{"package.json": scripts, "pnpm-lock.yaml": ""}, `[setup]
run = "pnpm install --frozen-lockfile"

[checks.test]
run = "pnpm run test"

[checks.types]
run = "pnpm run type-check"

[checks.lint]
run = "pnpm run lint"
`},
		"npm's placeholder isn't a test": {map[string]string{
			"package.json":      `{"scripts": {"test": "echo \"Error: no test specified\" && exit 1", "build": "tsc"}}`,
			"package-lock.json": "{}",
		}, `[setup]
run = "npm ci"

[checks.build]
run = "npm run build"
`},
		"python": {map[string]string{"requirements.txt": "flask\n", "requirements-dev.txt": "pytest\n"}, `[setup]
run = "python3 -m venv .venv && .venv/bin/python -m pip install -q -r requirements-dev.txt -r requirements.txt"

[checks.test]
run = ".venv/bin/python -m pytest"
`},
		"two languages in one folder": {map[string]string{"package.json": scripts, "yarn.lock": "# yarn lockfile v1\n", "Cargo.toml": "", "Cargo.lock": ""}, `[setup]
run = "yarn install --frozen-lockfile"

[checks.node-test]
run = "yarn run test"

[checks.types]
run = "yarn run type-check"

[checks.lint]
run = "yarn run lint"

[checks.rust-test]
run = "cargo test --locked"
`},
		"one folder down": {map[string]string{"api/go.mod": "", "Web App/package.json": scripts, "web/package.json": scripts}, `[setup]
run = "(cd 'web' && npm install)"

[checks.api-test]
run = "cd 'api' && go test ./..."

[checks.api-vet]
run = "cd 'api' && go vet ./..."

[checks.web-test]
run = "cd 'web' && npm run test"

[checks.web-types]
run = "cd 'web' && npm run type-check"

[checks.web-lint]
run = "cd 'web' && npm run lint"
`},
		"services from GitHub Actions": {map[string]string{
			"package.json": `{"scripts": {"test": "jest"}}`,
			".github/workflows/ci.yml": `
on: {pull_request: {}, push: {branches: [main]}}
env: {API_KEY: test}
jobs:
  old:
    services: {db: {image: "postgres:9.6"}}
  test:
    env:
      DATABASE_URL: postgresql+asyncpg://postgres:postgres@localhost:5432/app_test?ssl=disable
      REDIS_URL: redis://localhost:6379/1
      LIVE_URL: ${{ secrets.LIVE_URL }}
    services:
      db: {image: "pgvector/pgvector:pg16"}
      cache: {image: "redis:7-alpine"}
    steps:
      - {uses: actions/setup-node@v6, with: {node-version: 22}}
      - {run: npm test}
  odd:
    env: ${{ fromJSON('{}') }}
    steps: [{run: ./check.sh}]
`,
			".github/workflows/nightly.yml": "on: {schedule: [{cron: '0 0 * * *'}]}\njobs: {a: {services: {db: {image: 'postgres:18'}}}}\n",
		}, `node = "22"

[setup]
run = "npm install"

[services]
postgres = "16"
redis = "7"

[env]
DATABASE_URL = "postgresql+asyncpg://${PGUSER}@${PGHOST}:${PGPORT}/${PGDATABASE}?ssl=disable"
REDIS_URL = "redis://${REDIS_HOST}:${REDIS_PORT}/1"

[checks.test]
run = "npm run test"
`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := wrote(t, c.files); got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestInitThenGate(t *testing.T) {
	p := newProject(t, "")
	p.sh(p.dir, "git rm -q gate.toml; git commit -qm none")
	contains(t, p.expect(2, "init"), "can't tell how this repo is tested")

	p.write("go.mod", "module x\n\ngo 1.27\n")
	p.write("x.go", "package x\n")
	os.MkdirAll(filepath.Join(p.dir, ".github", "workflows"), 0o755)
	p.write(".github/workflows/ci.yml", "on: [pull_request]\nenv: {MODE: ci}\njobs: {a: {env: {KEY: '${{ secrets.KEY }}'}, steps: [{run: go vet ./...}, {run: 'make lint'}, {run: 'make docs'}]}}\n")
	p.write("CLAUDE.md", "# Rules\n")
	out := p.expect(0, "init")
	contains(t, out, "  [checks.test]\n  run = \"go test ./...\"")
	contains(t, out, "told coding agents about gate in CLAUDE.md")
	contains(t, out, "\n  # .github/workflows/ci.yml, job a\n  make lint\n  make docs\n")
	if strings.Contains(out, "job a\n  go vet") {
		t.Errorf("listed a command it already added:\n%s", out)
	}
	contains(t, out, "\n  KEY (a secret there)\n  MODE\n")
	contains(t, out, "commit gate.toml and CLAUDE.md on a branch")
	rules, _ := os.ReadFile(filepath.Join(p.dir, "CLAUDE.md"))
	if want := "# Rules\n\n## Checks\n\n" + agentRules; string(rules) != want {
		t.Errorf("CLAUDE.md is:\n%s", rules)
	}
	contains(t, p.expect(2, "init"), "there's already a gate.toml")

	p.sh(p.dir, "git add . && git commit -qm 'add gate'")
	contains(t, p.expect(0), "✓ test")
}

func TestAgentRulesAreAddedOnce(t *testing.T) {
	root := files(t, map[string]string{"AGENTS.md": "Hello", "CLAUDE.md": "@AGENTS.md\n"})
	for _, want := range []string{"AGENTS.md", ""} {
		changed, err := addAgentRules(root)
		if got := strings.Join(changed, " "); err != nil || got != want {
			t.Errorf("changed %q, want %q (%v)", got, want, err)
		}
	}
}

func TestHookRunsGateOnPush(t *testing.T) {
	source, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	p := newProject(t, "[checks.a]\nrun = 'test ! -e broken'")
	bin := filepath.Join(filepath.Dir(p.home), "gate-bin")
	p.sh(source, "go build -o '"+bin+"/gate' .")
	contains(t, p.expect(0, "init", "--hook"), "every git push")
	contains(t, p.expect(2, "init", "--hook"), "already a pre-push hook")

	// The hook looks for gate beside the program that wrote it, which here is this test.
	self, _ := os.Executable()
	hook := filepath.Join(p.dir, ".git", "hooks", "pre-push")
	text, _ := os.ReadFile(hook)
	contains(t, string(text), quote([]string{filepath.Dir(self)}))
	os.WriteFile(hook, []byte(strings.Replace(string(text), filepath.Dir(self), bin, 1)), 0o755)

	p.commit("fine", "")
	contains(t, p.sh(p.dir, "git push origin feature 2>&1"), "✓ a")
	p.commit("broken", "")
	contains(t, p.sh(p.dir, "git push origin feature 2>&1 && exit 1; git ls-remote origin feature"), p.sh(p.dir, "git rev-parse HEAD~1"))
	contains(t, p.sh(p.dir, "git worktree add -q ../other HEAD~1 && cd ../other && git push origin HEAD:refs/heads/other 2>&1"), "passed already")
	if out := p.sh(p.dir, "git push origin :other 2>&1"); strings.Contains(out, "owner/repo  ") {
		t.Errorf("tested before deleting a branch:\n%s", out)
	}
}

func TestHookLeavesOtherHooksAlone(t *testing.T) {
	p := newProject(t, "[checks.a]\nrun = 'true'")
	p.sh(p.dir, "git config core.hooksPath .husky/_")
	contains(t, p.expect(2, "init", "--hook"), "/.husky/_. Add the line `gate`")
	if _, err := os.Stat(filepath.Join(p.dir, ".husky")); err == nil {
		t.Error("wrote there anyway")
	}
}
