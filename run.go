package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errFailed = errors.New("checks failed")

type gate struct {
	repo  repo
	store store
	fresh bool

	mu  sync.Mutex
	out io.Writer
}

func (g *gate) say(format string, args ...any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fmt.Fprintf(g.out, format+"\n", args...)
}

type step struct {
	name   string
	check  string // its shards share a folder
	job    job
	state  state
	detail string
	took   time.Duration
}

// test runs every check on the target, or returns at once if the same files already passed.
func (g *gate) test(ctx context.Context, t target) error {
	g.say("%s  %s", g.repo.slug, t)
	// Before looking for a pass: a release can have the very files that passed for another branch.
	if cfg, found, err := g.repo.configAt(ctx, t.tree); err != nil {
		return err
	} else if found && !cfg.covers(t.base) {
		return fmt.Errorf("these checks only cover merges into %s, not %s", strings.Join(cfg.Bases, ", "), t.base)
	}
	if g.reuse(t) {
		return nil
	}
	unlock, err := g.store.lock(ctx, g.repo.slug+" "+short(t.head), func(who string) { g.say("  waiting for %s", who) })
	if err != nil {
		return err
	}
	defer unlock()
	if g.reuse(t) { // whoever we waited for may have tested the same files
		return nil
	}
	if err := sweep(g.store.runs()); err != nil {
		return err
	}
	g.store.pruneLogs()
	// From here an older pass no longer stands: a rerun that fails must not leave it behind.
	if err := g.store.dropPass(g.repo.slug, t.tree); err != nil {
		return err
	}

	start := time.Now()
	steps, err := g.runChecks(ctx, t)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	took := time.Since(start).Round(time.Second)
	if !allPassed(steps) {
		g.say("failed in %s", took)
		return errFailed
	}
	p := pass{Head: t.head, Base: t.base + "@" + t.baseHead, At: time.Now().UTC(), Took: took.String()}
	for _, s := range steps {
		p.Checked = append(p.Checked, s.name)
	}
	if err := g.store.savePass(g.repo.slug, t.tree, p); err != nil {
		return err
	}
	g.say("passed in %s", took)
	return nil
}

func (g *gate) reuse(t target) bool {
	if g.fresh {
		return false
	}
	p, ok := g.store.findPass(g.repo.slug, t.tree)
	if ok {
		g.say("passed already, %s", p.At.Local().Format("2 Jan 15:04"))
	}
	return ok
}

// allPassed is the only way to a pass: at least one step, and each one reported success.
func allPassed(steps []*step) bool {
	for _, s := range steps {
		if s.state != passed {
			return false
		}
	}
	return len(steps) > 0
}

func (g *gate) runChecks(ctx context.Context, t target) (steps []*step, err error) {
	runDir, err := os.MkdirTemp(g.store.runs(), "")
	if err != nil {
		return nil, err
	}
	defer func() {
		if cleanErr := removeAll(runDir); cleanErr != nil {
			err = errors.Join(err, fmt.Errorf("cleaning up: %w", cleanErr))
		}
	}()
	logDir, err := g.store.newLogDir(g.repo.slug, t)
	if err != nil {
		return nil, err
	}
	src := filepath.Join(runDir, "src")
	if err := g.repo.checkout(ctx, t, src); err != nil {
		return nil, err
	}
	cfg, err := loadConfig(filepath.Join(src, configFile))
	if err != nil {
		return nil, err
	}
	checks, err := planChecks(ctx, cfg, src)
	if err != nil {
		return nil, err
	}
	if cfg.Setup.Run != "" {
		steps = append(steps, &step{name: "setup", job: job{run: cfg.Setup.Run, timeout: time.Duration(cfg.Setup.Timeout)}})
	}
	setup := steps
	steps = append(steps, checks...)

	path := os.Getenv("PATH")
	if want, err := wantedNode(src, cfg.Node); err != nil {
		return nil, err
	} else if want != "" {
		dir, version, err := findNode(want)
		if err != nil {
			return nil, err
		}
		path = dir + string(os.PathListSeparator) + path
		g.say("  node %s", version)
	}
	var pg *postgres
	if cfg.Services.Postgres != "" {
		if pg, err = startPostgres(ctx, cfg.Services.Postgres, runDir, logDir); err != nil {
			return nil, err
		}
		defer pg.stop()
	}
	for i, s := range steps {
		tmp := filepath.Join(runDir, "tmp"+strconv.Itoa(i))
		if err := os.Mkdir(tmp, 0o700); err != nil {
			return nil, err
		}
		env := checkEnv(tmp)
		env["PATH"] = path
		if pg != nil {
			// Test suites often refuse a database whose name doesn't end like this.
			database := "gate_" + strconv.Itoa(i) + "_test"
			if err := pg.createDatabase(ctx, database); err != nil {
				return nil, err
			}
			maps.Copy(env, pg.env(database))
		}
		if cfg.Services.Redis != "" {
			r, err := startRedis(ctx, cfg.Services.Redis, runDir, logDir, i)
			if err != nil {
				return nil, err
			}
			defer r.stop()
			maps.Copy(env, map[string]string{"REDIS_HOST": "127.0.0.1", "REDIS_PORT": r.port})
		}
		if err := addEnv(env, cfg.Env); err != nil {
			return nil, err
		}
		s.job.dir, s.job.env, s.job.runDir = src, env, runDir
		s.job.log = filepath.Join(logDir, strings.NewReplacer(" ", "-", "/", "-of-").Replace(s.name)+".log")
	}

	g.runSteps(ctx, setup, 1)
	if len(setup) > 0 && !allPassed(setup) {
		return steps, nil
	}
	if err := separate(ctx, checks, src, runDir); err != nil {
		return nil, err
	}
	g.runSteps(ctx, checks, cfg.Jobs)
	return steps, nil
}

// separate gives each check its own copy of the folder setup prepared, so that a build and a
// type-check can't trip over each other's files.
func separate(ctx context.Context, checks []*step, src, runDir string) error {
	folders := map[string]string{checks[0].check: src}
	for _, s := range checks {
		if folders[s.check] == "" {
			folders[s.check] = filepath.Join(runDir, "check-"+s.check)
		}
		s.job.dir = folders[s.check]
	}
	errs := make(chan error, len(folders))
	for _, dir := range folders {
		go func() {
			if dir == src {
				errs <- nil
				return
			}
			errs <- copyTree(ctx, src, dir)
		}()
	}
	var err error
	for range folders {
		err = errors.Join(err, <-errs)
	}
	return err
}

// runSteps starts steps in order, at most jobs at a time.
func (g *gate) runSteps(ctx context.Context, steps []*step, jobs int) {
	slots := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for _, s := range steps {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			start := time.Now()
			s.state, s.detail = execute(ctx, s.job)
			s.took = time.Since(start).Round(100 * time.Millisecond)
			g.report(s)
		})
	}
	wg.Wait()
}

func (g *gate) report(s *step) {
	switch s.state {
	case passed:
		g.say("  ✓ %-12s %s", s.name, s.took)
	case cancelled:
	default:
		g.say("  ✗ %-12s %s  %s\n%s\n    log: %s", s.name, s.took, s.detail, tail(s.job.log, 40), s.job.log)
	}
}

func tail(file string, lines int) string {
	data, err := os.ReadFile(file)
	if err != nil {
		return "    " + err.Error()
	}
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	return "    " + strings.Join(all[max(0, len(all)-lines):], "\n    ")
}

var reference = regexp.MustCompile(`\$\{(\w+)\}`)

// addEnv fills in ${NAME} from what gate provides, such as ${PGPORT}. An unknown name is an error,
// because an empty value could send a test to its default database.
func addEnv(env, extra map[string]string) error {
	provided := maps.Clone(env)
	for k, v := range extra {
		var missing string
		env[k] = reference.ReplaceAllStringFunc(v, func(ref string) string {
			name := reference.FindStringSubmatch(ref)[1]
			value, ok := provided[name]
			if !ok {
				missing = name
			}
			return value
		})
		if missing != "" {
			return fmt.Errorf("%s: env.%s uses ${%s}, which gate doesn't provide", configFile, k, missing)
		}
	}
	return nil
}

func planChecks(ctx context.Context, cfg config, src string) ([]*step, error) {
	var steps []*step
	for _, name := range cfg.order {
		c := cfg.Checks[name]
		groups := make([][]string, c.Shards)
		if c.Files != "" {
			out, err := output(ctx, src, "git", "-c", "core.quotePath=false", "ls-files", "-z", "--", ":(glob)"+c.Files)
			if err != nil {
				return nil, err
			}
			files := strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
			if len(files) == 0 {
				return nil, fmt.Errorf("%s: checks.%s.files matches nothing: %s", configFile, name, c.Files)
			}
			groups = split(files, c.Shards, func(f string) int64 {
				if info, err := os.Stat(filepath.Join(src, f)); err == nil {
					return info.Size()
				}
				return 0
			})
		}
		for i, files := range groups {
			s := &step{name: name, check: name}
			if len(groups) > 1 {
				s.name = fmt.Sprintf("%s %d/%d", name, i+1, len(groups))
			}
			run := strings.NewReplacer(
				"{files}", quote(files), "{shard}", strconv.Itoa(i+1), "{shards}", strconv.Itoa(len(groups)),
			).Replace(c.Run)
			s.job = job{run: run, timeout: time.Duration(c.Timeout)}
			steps = append(steps, s)
		}
	}
	return steps, nil
}

// split shares files between at most n groups of about the same total size. Every file lands in
// exactly one group and no group is empty.
func split(files []string, n int, size func(string) int64) [][]string {
	bySize := append([]string(nil), files...)
	sort.SliceStable(bySize, func(i, j int) bool { return size(bySize[i]) > size(bySize[j]) })
	groups := make([][]string, min(n, len(files)))
	totals := make([]int64, len(groups))
	for i, f := range bySize {
		lightest := i
		if i >= len(groups) {
			lightest = 0
			for g := range totals {
				if totals[g] < totals[lightest] {
					lightest = g
				}
			}
		}
		groups[lightest] = append(groups[lightest], f)
		totals[lightest] += size(f)
	}
	return groups
}

func quote(files []string) string {
	quoted := make([]string, len(files))
	for i, f := range files {
		quoted[i] = "'" + strings.ReplaceAll(f, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}
