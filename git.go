package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
)

type repo struct {
	root string // the checkout gate was started in
	git  string // the .git folder its worktrees share
	slug string // owner/name on GitHub
}

// target is what a run tests: a commit as it will be once merged into its base.
type target struct {
	head     string
	base     string // branch name
	baseHead string
	tree     string
}

func (t target) String() string {
	return fmt.Sprintf("%s + %s@%s", short(t.head), t.base, short(t.baseHead))
}

func short(sha string) string { return sha[:min(8, len(sha))] }

func output(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	// Started from a git hook, these would point git at the wrong repo.
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") || strings.HasPrefix(kv, "GIT_SSH") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = fmt.Errorf("%s %s: %s: %w", name, args[0], msg, err)
		} else {
			err = fmt.Errorf("%s %s: %w", name, args[0], err)
		}
	}
	return strings.TrimSpace(string(out)), err
}

func (r repo) run(ctx context.Context, args ...string) (string, error) {
	return output(ctx, r.root, "git", args...)
}

var githubURL = regexp.MustCompile(`[:/]([^/:]+/[^/]+?)(\.git)?/?$`)

func openRepo(ctx context.Context, dir string) (repo, error) {
	root, err := output(ctx, dir, "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return repo{}, err
	}
	r := repo{root: root}
	if r.git, err = r.run(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir"); err != nil {
		return repo{}, err
	}
	url, err := r.run(ctx, "remote", "get-url", "origin")
	if err != nil {
		return repo{}, err
	}
	m := githubURL.FindStringSubmatch(url)
	if m == nil {
		return repo{}, fmt.Errorf("can't read owner/name from the origin address %q", url)
	}
	r.slug = m[1]
	return r, nil
}

// configAt reads the config in a commit or tree. found is false if there isn't one.
func (r repo) configAt(ctx context.Context, tree string) (c config, found bool, err error) {
	file, err := r.run(ctx, "ls-tree", "--name-only", "--full-tree", tree, configFile)
	if err != nil || file == "" {
		return config{}, false, err
	}
	text, err := r.run(ctx, "show", tree+":"+configFile)
	if err != nil {
		return config{}, false, err
	}
	c, err = parseConfig(text)
	return c, true, err
}

func (r repo) defaultBase(ctx context.Context) string {
	if ref, err := r.run(ctx, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimPrefix(ref, "origin/")
	}
	return "main"
}

// merged works out the files that merging head into base would give, without touching a checkout.
func (r repo) merged(ctx context.Context, head, base string) (target, error) {
	ref := "refs/remotes/origin/" + base
	if _, err := r.run(ctx, "fetch", "--quiet", "origin", "+refs/heads/"+base+":"+ref); err != nil {
		return target{}, err
	}
	t := target{head: head, base: base}
	var err error
	if t.baseHead, err = r.run(ctx, "rev-parse", "--verify", ref+"^{commit}"); err != nil {
		return target{}, err
	}
	out, err := r.run(ctx, "merge-tree", "--write-tree", "--name-only", "--no-messages", t.head, t.baseHead)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		files := strings.Split(out, "\n")[1:]
		return target{}, fmt.Errorf("%s conflicts with %s in %s", short(head), base, strings.Join(files, ", "))
	}
	if err != nil {
		return target{}, err
	}
	t.tree = out
	return t, nil
}

// checkout puts the merged files in dir. It's a separate clone, so nothing a check does in it
// can reach the real repo, and ignored files such as .env and node_modules aren't there.
func (r repo) checkout(ctx context.Context, t target, dir string) error {
	commit, err := r.run(ctx, "-c", "user.name=gate", "-c", "user.email=gate@localhost", "-c", "commit.gpgsign=false",
		"commit-tree", t.tree, "-p", t.head, "-p", t.baseHead, "-m", "gate: "+t.String())
	if err != nil {
		return err
	}
	noHooks := []string{"-c", "core.hooksPath=/dev/null"}
	if _, err := r.run(ctx, append(noHooks, "clone", "--quiet", "--shared", "--no-checkout", r.git, dir)...); err != nil {
		return err
	}
	if _, err := output(ctx, dir, "git", append(noHooks, "checkout", "--quiet", "--detach", commit)...); err != nil {
		return err
	}
	_, err = output(ctx, dir, "git", "remote", "remove", "origin")
	return err
}

func (r repo) uncommitted(ctx context.Context) int {
	out, err := r.run(ctx, "status", "--porcelain")
	if err != nil || out == "" {
		return 0
	}
	return len(strings.Split(out, "\n"))
}
