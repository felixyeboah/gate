package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const statusContext = "gate"

func (g *gate) gh(ctx context.Context, args ...string) (string, error) {
	return output(ctx, g.repo.root, "gh", args...)
}

// post puts the result on the commit in GitHub. A commit that isn't pushed yet has nowhere to put it.
func (g *gate) post(ctx context.Context, t target, result error) error {
	state, verb := "success", "Passed"
	if errors.Is(result, errFailed) {
		state, verb = "failure", "Failed"
	} else if result != nil {
		return nil // stopped or couldn't run, which says nothing about the code
	}
	_, err := g.gh(ctx, "api", "--silent", "-X", "POST", "repos/"+g.repo.slug+"/statuses/"+t.head,
		"-f", "state="+state, "-f", "context="+statusContext,
		"-f", fmt.Sprintf("description=%s with %s@%s", verb, t.base, short(t.baseHead)))
	if err != nil && strings.Contains(err.Error(), "No commit found for SHA") {
		return nil
	}
	return err
}

func (g *gate) testAndPost(ctx context.Context, t target) error {
	result := g.test(ctx, t)
	if err := g.post(ctx, t, result); err != nil {
		g.say("couldn't post the result to GitHub: %v", err)
	}
	return result
}

// pr tests the current commit, and only if it passes pushes that commit and opens a PR.
func (g *gate) pr(ctx context.Context, base string, createArgs []string) error {
	branch, err := g.repo.run(ctx, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return errors.New("not on a branch")
	}
	head, base, err := g.current(ctx, base)
	if err != nil {
		return err
	}
	if branch == base {
		return fmt.Errorf("you're on %s. Make a branch first", base)
	}
	t, err := g.repo.merged(ctx, head, base)
	if err != nil {
		return err
	}
	if err := g.test(ctx, t); err != nil {
		if postErr := g.post(ctx, t, err); postErr != nil {
			g.say("couldn't post the result to GitHub: %v", postErr)
		}
		return err
	}
	// Push the commit that was tested, even if the branch has moved on since.
	if _, err := g.repo.run(ctx, "push", "--quiet", "origin", head+":refs/heads/"+branch); err != nil {
		return err
	}
	g.say("pushed %s", branch)
	if _, err := g.repo.run(ctx, "branch", "--quiet", "--set-upstream-to=origin/"+branch, branch); err != nil {
		return err
	}
	if err := g.post(ctx, t, nil); err != nil {
		return err
	}
	open, err := g.gh(ctx, "pr", "list", "-R", g.repo.slug, "--head", branch, "--base", base, "--state", "open",
		"--json", "url", "-q", ".[].url")
	if err != nil {
		return err
	}
	if open != "" {
		g.say("already open: %s", open)
		return nil
	}
	if len(createArgs) == 0 {
		createArgs = []string{"--fill"}
	}
	url, err := g.gh(ctx, append([]string{"pr", "create", "-R", g.repo.slug, "--head", branch, "--base", base}, createArgs...)...)
	if err != nil {
		return err
	}
	g.say("opened %s", url)
	return nil
}

type pullRequest struct {
	State, URL        string
	HeadRefOid        string
	BaseRefName       string
	IsDraft           bool
	IsCrossRepository bool
}

func (g *gate) pullRequest(ctx context.Context, number string) (pullRequest, error) {
	var p pullRequest
	out, err := g.gh(ctx, "pr", "view", number, "-R", g.repo.slug, "--json", "state,url,headRefOid,baseRefName,isDraft,isCrossRepository")
	if err != nil {
		return p, err
	}
	return p, json.Unmarshal([]byte(out), &p)
}

// merge merges a PR only when its latest commit has passed together with the latest base.
func (g *gate) merge(ctx context.Context, number string) error {
	p, err := g.pullRequest(ctx, number)
	if err != nil {
		return err
	}
	switch {
	case p.State != "OPEN":
		return fmt.Errorf("#%s is %s", number, strings.ToLower(p.State))
	case p.IsDraft:
		return fmt.Errorf("#%s is a draft", number)
	case p.IsCrossRepository:
		return fmt.Errorf("#%s comes from a fork, and gate won't run a stranger's code on this machine", number)
	}
	ref := "refs/gate/pr-" + number
	if _, err := g.repo.run(ctx, "fetch", "--quiet", "origin", "+refs/pull/"+number+"/head:"+ref); err != nil {
		return err
	}
	defer g.repo.run(context.WithoutCancel(ctx), "update-ref", "-d", ref)
	head, err := g.repo.run(ctx, "rev-parse", "--verify", ref+"^{commit}")
	if err != nil {
		return err
	}
	if head != p.HeadRefOid {
		return fmt.Errorf("#%s just changed. Try again", number)
	}
	t, err := g.repo.merged(ctx, head, p.BaseRefName)
	if err != nil {
		return err
	}
	for {
		if err := g.testAndPost(ctx, t); err != nil {
			return err
		}
		latest, err := g.repo.merged(ctx, head, p.BaseRefName)
		if err != nil {
			return err
		}
		if latest.tree == t.tree {
			break
		}
		g.say("%s moved while this ran, so testing again", p.BaseRefName)
		t = latest
		g.fresh = false
	}
	cfg, _, err := g.repo.configAt(ctx, t.tree)
	if err != nil {
		return err
	}
	if _, err := g.gh(ctx, "pr", "merge", number, "-R", g.repo.slug, "--"+cfg.Merge.method(p.BaseRefName), "--match-head-commit", head); err != nil {
		// GitHub can merge and then lose the reply.
		if p, viewErr := g.pullRequest(ctx, number); viewErr != nil || p.State != "MERGED" {
			return err
		}
	}
	return g.confirmMerge(ctx, number, t)
}

// confirmMerge checks that GitHub really merged, and that the result is what was tested.
func (g *gate) confirmMerge(ctx context.Context, number string, t target) error {
	p, err := g.pullRequest(ctx, number)
	if err != nil {
		return err
	}
	if p.State != "MERGED" {
		return fmt.Errorf("GitHub accepted the merge but #%s is still %s", number, strings.ToLower(p.State))
	}
	oid, err := g.gh(ctx, "pr", "view", number, "-R", g.repo.slug, "--json", "mergeCommit", "-q", ".mergeCommit.oid")
	if err != nil {
		return err
	}
	if _, err := g.repo.run(ctx, "fetch", "--quiet", "origin", "+refs/heads/"+t.base+":refs/remotes/origin/"+t.base); err != nil {
		return err
	}
	tree, err := g.repo.run(ctx, "rev-parse", "--verify", oid+"^{tree}")
	if err != nil {
		return err
	}
	if tree != t.tree {
		return fmt.Errorf("merged as %s, but %s changed in the last second, so that mix wasn't tested", short(oid), t.base)
	}
	g.say("merged as %s", short(oid))
	return nil
}
