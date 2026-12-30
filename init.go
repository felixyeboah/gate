package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed agents.md
var agentRules string

const rulesHeading = "## Checks"

// found is what init can tell about a repo from its files.
type found struct {
	setup    []string
	checks   []foundCheck
	usesNode bool
	node     string
	postgres string
	redis    string
	env      map[string]string
}

type foundCheck struct{ language, name, run string }

func (f *found) add(language, name, run string) {
	f.checks = append(f.checks, foundCheck{language, name, run})
}

// initRepo writes a first gate.toml from what the repo already says about itself, and tells coding
// agents to use it. It never changes a gate.toml that exists.
func (g *gate) initRepo(ctx context.Context, hook bool) error {
	file := filepath.Join(g.repo.root, configFile)
	_, err := os.Lstat(file)
	exists := err == nil
	switch {
	case exists && !hook:
		return fmt.Errorf("there's already a %s", configFile)
	case !exists:
		if err := g.writeConfig(file); err != nil {
			return err
		}
	}
	if hook {
		return g.addHook(ctx)
	}
	return nil
}

func (g *gate) writeConfig(file string) error {
	flows, err := readWorkflows(g.repo.root)
	if err != nil {
		return err
	}
	f, err := inspect(g.repo.root)
	if err != nil {
		return err
	}
	f.addWorkflows(g.repo.root, flows)
	if len(f.checks) == 0 {
		g.reportWorkflows(flows, "")
		return fmt.Errorf("can't tell how this repo is tested. Write %s by hand", configFile)
	}
	text := f.toml()
	if _, err := parseConfig(text); err != nil {
		return fmt.Errorf("wrote something wrong, please report it: %w", err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		return err
	}
	g.say("wrote %s\n\n%s", configFile, indent(text))
	rules, err := addAgentRules(g.repo.root)
	if err != nil {
		return err
	}
	for _, name := range rules {
		g.say("told coding agents about gate in %s", name)
	}
	g.reportWorkflows(flows, text)
	if f.postgres != "" {
		g.say("every check starts with an empty database, so migrate it in the check that needs it, before its tests\n")
	}
	g.say("next: read %s, commit %s on a branch and run gate", configFile, strings.Join(append([]string{configFile}, rules...), " and "))
	return nil
}

func indent(text string) string {
	return "  " + strings.ReplaceAll(strings.TrimRight(text, "\n"), "\n", "\n  ") + "\n"
}

// inspect looks at the top of the repo, and one folder down if there's nothing there.
func inspect(root string) (*found, error) {
	f := &found{env: map[string]string{}}
	if err := f.inspectDir(root, ""); err != nil || len(f.checks) > 0 {
		return f, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() && checkName.MatchString(strings.ToLower(name)) && name != "node_modules" && name != "vendor" {
			if err := f.inspectDir(filepath.Join(root, name), name); err != nil {
				return nil, err
			}
		}
	}
	return f, nil
}

func (f *found) inspectDir(dir, sub string) error {
	here := &found{}
	for _, look := range []func(*found, string) error{inspectNode, inspectGo, inspectPython, inspectRust} {
		if err := look(here, dir); err != nil {
			return err
		}
	}
	f.usesNode = f.usesNode || here.usesNode
	taken := map[string]int{}
	for _, c := range here.checks {
		taken[c.name]++
	}
	for _, s := range here.setup {
		if sub != "" {
			s = "(cd " + quote([]string{sub}) + " && " + s + ")"
		}
		f.setup = append(f.setup, s)
	}
	for _, c := range here.checks {
		if taken[c.name] > 1 { // two languages side by side
			c.name = c.language + "-" + c.name
		}
		if sub != "" {
			c.name = strings.ToLower(sub) + "-" + c.name
			c.run = "cd " + quote([]string{sub}) + " && " + c.run
		}
		f.checks = append(f.checks, c)
	}
	return nil
}

func inspectNode(f *found, dir string) error {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return fmt.Errorf("package.json: %w", err)
	}
	tool, install := "npm", "npm install"
	yarnLock, _ := os.ReadFile(filepath.Join(dir, "yarn.lock"))
	switch {
	case has(dir, "pnpm-lock.yaml"):
		tool, install = "pnpm", "pnpm install --frozen-lockfile"
	case has(dir, "bun.lock"), has(dir, "bun.lockb"):
		tool, install = "bun", "bun install --frozen-lockfile"
	case strings.Contains(string(yarnLock), "yarn lockfile v1"):
		tool, install = "yarn", "yarn install --frozen-lockfile"
	case len(yarnLock) > 0:
		tool, install = "yarn", "yarn install --immutable"
	case has(dir, "package-lock.json"):
		install = "npm ci"
	}
	for _, c := range []struct {
		name    string
		scripts []string
	}{
		{"test", []string{"test:ci", "test"}},
		{"build", []string{"build"}},
		{"types", []string{"typecheck", "type-check", "check-types", "types", "tsc"}},
		{"lint", []string{"lint"}},
		{"format", []string{"format:check", "fmt:check", "check:format"}},
	} {
		for _, script := range c.scripts {
			if text := pkg.Scripts[script]; text != "" && !strings.Contains(text, "no test specified") {
				f.add("node", c.name, tool+" run "+script)
				break
			}
		}
	}
	if len(f.checks) > 0 {
		f.usesNode = true
		f.setup = append(f.setup, install)
	}
	return nil
}

func inspectGo(f *found, dir string) error {
	if has(dir, "go.mod") {
		f.add("go", "test", "go test ./...")
		f.add("go", "vet", "go vet ./...")
	}
	return nil
}

func inspectRust(f *found, dir string) error {
	if has(dir, "Cargo.toml") {
		locked := ""
		if has(dir, "Cargo.lock") {
			locked = " --locked"
		}
		f.add("rust", "test", "cargo test"+locked)
	}
	return nil
}

func inspectPython(f *found, dir string) error {
	project, _ := os.ReadFile(filepath.Join(dir, "pyproject.toml"))
	requirements, err := filepath.Glob(filepath.Join(dir, "requirements*.txt"))
	if err != nil {
		return err
	}
	says := string(project)
	var install string
	for _, file := range requirements {
		text, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		says += string(text)
		install += " -r " + filepath.Base(file)
	}
	switch {
	case has(dir, "uv.lock"):
		install = "uv sync --locked"
	case install != "":
		install = "python3 -m venv .venv && .venv/bin/python -m pip install -q" + install
	default:
		return nil // poetry and others each keep their environment somewhere else
	}
	before := len(f.checks)
	if strings.Contains(says, "pytest") || has(dir, "pytest.ini") {
		f.add("python", "test", ".venv/bin/python -m pytest")
	}
	if strings.Contains(says, "ruff") {
		f.add("python", "lint", ".venv/bin/python -m ruff check .")
	}
	if len(f.checks) > before {
		f.setup = append(f.setup, install)
	}
	return nil
}

func has(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func (f *found) toml() string {
	var b strings.Builder
	if f.node != "" {
		fmt.Fprintf(&b, "node = %s\n", strconv.Quote(f.node))
	}
	section := func(name string) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "[%s]\n", name)
	}
	if len(f.setup) > 0 {
		section("setup")
		if len(f.setup) == 1 {
			fmt.Fprintf(&b, "run = %s\n", strconv.Quote(f.setup[0]))
		} else {
			fmt.Fprintf(&b, "run = '''\n%s\n'''\n", strings.Join(f.setup, "\n"))
		}
	}
	if f.postgres != "" || f.redis != "" {
		section("services")
		if f.postgres != "" {
			fmt.Fprintf(&b, "postgres = %s\n", strconv.Quote(f.postgres))
		}
		if f.redis != "" {
			fmt.Fprintf(&b, "redis = %s\n", strconv.Quote(f.redis))
		}
	}
	if len(f.env) > 0 {
		section("env")
		for _, k := range slices.Sorted(maps.Keys(f.env)) {
			fmt.Fprintf(&b, "%s = %s\n", k, strconv.Quote(f.env[k]))
		}
	}
	for _, c := range f.checks {
		section("checks." + c.name)
		fmt.Fprintf(&b, "run = %s\n", strconv.Quote(c.run))
	}
	return b.String()
}

// addAgentRules adds a section to the files coding agents read, and returns the ones it changed.
func addAgentRules(root string) ([]string, error) {
	var files []string
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		info, err := os.Lstat(filepath.Join(root, name))
		if err == nil && info.Mode().IsRegular() { // a link is most likely to the other one
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		files = []string{"AGENTS.md"}
	}
	var changed []string
	for _, name := range files {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return changed, err
		}
		text := string(data)
		if mentionsGate.MatchString(text) || name == "CLAUDE.md" && strings.Contains(text, "@AGENTS.md") {
			continue
		}
		if text = strings.TrimRight(text, "\n"); text != "" {
			text += "\n\n"
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte(text+rulesHeading+"\n\n"+agentRules), 0o644); err != nil {
			return changed, err
		}
		changed = append(changed, name)
	}
	return changed, nil
}

var mentionsGate = regexp.MustCompile("`gate( [a-z]+)?`")

const hookScript = `#!/bin/sh
# Added by gate init --hook. To push once without it: git push --no-verify
head=$(git rev-parse HEAD)
while read -r _ pushed _; do
  [ "$pushed" = "$head" ] && test=yes
done
[ -z "$test" ] && exit 0
PATH=%s:"$PATH" exec gate </dev/null
`

func (g *gate) addHook(ctx context.Context) error {
	file, err := g.repo.run(ctx, "rev-parse", "--path-format=absolute", "--git-path", "hooks/pre-push")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(file, g.repo.git+"/") { // husky's, or one folder for every repo
		return fmt.Errorf("git takes this repo's hooks from %s. Add the line `gate` to the pre-push hook there", filepath.Dir(file))
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("there's already a pre-push hook. Add the line `gate` to %s", file)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, hookScript, quote([]string{filepath.Dir(self)}))
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	g.say("every git push from this clone now runs gate first")
	return nil
}
