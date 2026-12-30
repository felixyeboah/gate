// gate runs a repo's checks on this machine, and merges only what passed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const usage = `gate init            write a first gate.toml for this repo
gate                 test the current commit, merged with its base
gate pr              test, then push and open a PR (extra flags go to gh pr create)
gate merge <number>  merge a PR, only if it passes with the latest base

--base <branch>      use another base branch (gate, gate pr)
--fresh              test again even if these files already passed
--only <checks>      run just these, such as lint,test. Never counts as a pass (gate)
--hook               also run gate before every git push from this clone (gate init)
--version            print the version
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	os.Exit(cli(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

// cli returns 0 for a pass, 1 for failed checks, 2 when gate couldn't do its job, 130 when stopped.
func cli(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	err := dispatch(ctx, args, stdout)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(stdout, usage)
		return 0
	case ctx.Err() != nil:
		fmt.Fprintln(stderr, "stopped")
		return 130
	case errors.Is(err, errFailed):
		return 1
	}
	fmt.Fprintln(stderr, "gate:", err)
	return 2
}

func dispatch(ctx context.Context, args []string, stdout io.Writer) error {
	command := ""
	if len(args) > 0 && slices.Contains([]string{"init", "pr", "merge"}, args[0]) {
		command, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("gate", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	fresh := flags.Bool("fresh", false, "")
	base := flags.String("base", "", "")
	only := flags.String("only", "", "")
	hook := flags.Bool("hook", false, "")
	version := flags.Bool("version", false, "")
	var number string
	var createArgs []string
	switch command {
	case "merge":
		args = slices.DeleteFunc(slices.Clone(args), func(a string) bool {
			_, err := strconv.ParseUint(a, 10, 31)
			if err == nil && number == "" {
				number = a
				return true
			}
			return false
		})
	case "pr":
		args, createArgs = ownFlags(args)
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("don't know %q\n\n%s", flags.Arg(0), usage)
	}
	if *version {
		if info, ok := debug.ReadBuildInfo(); ok {
			fmt.Fprintln(stdout, info.Main.Version)
		}
		return nil
	}
	if command == "init" && (*fresh || *base != "" || *only != "") || command != "init" && *hook {
		return errors.New("use: gate init [--hook]")
	}
	if command != "" && *only != "" {
		return fmt.Errorf("gate %s needs every check, so it can't take --only", command)
	}
	if command == "merge" && (number == "" || *base != "") {
		return errors.New("use: gate merge <number>")
	}

	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	r, err := openRepo(ctx, dir)
	if err != nil {
		return err
	}
	s, err := openStore()
	if err != nil {
		return err
	}
	g := &gate{repo: r, store: s, fresh: *fresh, out: stdout, width: terminalWidth(stdout)}
	if *only != "" {
		g.only = strings.Split(*only, ",")
	}
	switch command {
	case "init":
		return g.initRepo(ctx, *hook)
	case "pr":
		return g.pr(ctx, *base, createArgs)
	case "merge":
		return g.merge(ctx, number)
	}
	head, onto, err := g.current(ctx, *base)
	if err != nil {
		return err
	}
	t, err := g.repo.merged(ctx, head, onto)
	if err != nil {
		return err
	}
	if len(g.only) > 0 {
		return g.test(ctx, t)
	}
	return g.testAndPost(ctx, t)
}

// current reads the commit to test and the branch it will merge into. The commit may be older than
// its base's gate.toml. The checks come from the merged files, so that's fine.
func (g *gate) current(ctx context.Context, base string) (string, string, error) {
	head, err := g.repo.run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", "", err
	}
	if base == "" {
		cfg, _, err := g.repo.configAt(ctx, head)
		if err != nil {
			return "", "", err
		}
		base = cfg.Base
	}
	if base == "" {
		base = g.repo.defaultBase(ctx)
	}
	if n := g.repo.uncommitted(ctx); n > 0 {
		g.say("not testing %d uncommitted %s", n, map[bool]string{true: "file", false: "files"}[n == 1])
	}
	return head, base, nil
}

// ownFlags separates gate's flags from the ones meant for gh pr create.
func ownFlags(args []string) (own, rest []string) {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--fresh", "-h", "--help":
			own = append(own, args[i])
		case "--base", "--only":
			own = append(own, args[i:min(i+2, len(args))]...)
			i++
		default:
			rest = append(rest, args[i])
		}
	}
	return own, rest
}
