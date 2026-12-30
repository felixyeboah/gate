package main

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const configFile = "gate.toml"

type config struct {
	Base     string            `toml:"base"`
	Bases    []string          `toml:"bases"`
	Node     string            `toml:"node"`
	Jobs     int               `toml:"jobs"`
	Setup    command           `toml:"setup"`
	Services services          `toml:"services"`
	Env      map[string]string `toml:"env"`
	Checks   map[string]check  `toml:"checks"`
	Merge    merge             `toml:"merge"`

	order []string // check names as written
}

type command struct {
	Run     string   `toml:"run"`
	Timeout duration `toml:"timeout"`
}

type services struct {
	Postgres string `toml:"postgres"`
	Redis    string `toml:"redis"`
}

type check struct {
	Run     string   `toml:"run"`
	Files   string   `toml:"files"`
	Bases   []string `toml:"bases"`
	Shards  int      `toml:"shards"`
	Timeout duration `toml:"timeout"`
}

type merge struct {
	Method string            `toml:"method"`
	Into   map[string]string `toml:"into"`
}

func (m merge) method(base string) string {
	if method := m.Into[base]; method != "" {
		return method
	}
	return m.Method
}

type duration time.Duration

func (d *duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err == nil && v <= 0 {
		err = errors.New("must be more than zero")
	}
	*d = duration(v)
	return err
}

const defaultTimeout = duration(20 * time.Minute)

var (
	checkName    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	majorVersion = regexp.MustCompile(`^[0-9]+$`)
)

// checksFor lists the checks a merge into base needs, as written.
func (c config) checksFor(base string) (needed, others []string) {
	for _, name := range c.order {
		if bases := c.Checks[name].Bases; len(bases) == 0 || slices.Contains(bases, base) {
			needed = append(needed, name)
		} else {
			others = append(others, name)
		}
	}
	return needed, others
}

// named returns the checks called names, in the order written.
func (c config) named(names []string) ([]string, error) {
	for _, name := range names {
		if _, ok := c.Checks[name]; !ok {
			return nil, fmt.Errorf("no check called %q. There's %s", name, strings.Join(c.order, ", "))
		}
	}
	var found []string
	for _, name := range c.order {
		if slices.Contains(names, name) {
			found = append(found, name)
		}
	}
	return found, nil
}

// covers says whether these checks are enough for a merge into base.
func (c config) covers(base string) bool {
	return len(c.Bases) == 0 || slices.Contains(c.Bases, base)
}

// parseConfig is strict: a misspelled key could otherwise drop a check without anyone noticing.
func parseConfig(text string) (config, error) {
	var c config
	fail := func(format string, args ...any) (config, error) {
		return config{}, fmt.Errorf("%s: %s", configFile, fmt.Sprintf(format, args...))
	}
	meta, err := toml.Decode(text, &c)
	if err != nil {
		return fail("%v", err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return fail("unknown key %q", unknown[0].String())
	}
	for _, key := range meta.Keys() {
		if len(key) == 2 && key[0] == "checks" {
			c.order = append(c.order, key[1])
		}
	}
	if len(c.order) != len(c.Checks) {
		return fail("write each check as its own [checks.<name>]")
	}
	if meta.IsDefined("jobs") && c.Jobs < 1 {
		return fail("jobs must be 1 or more")
	}
	if c.Jobs == 0 {
		c.Jobs = runtime.NumCPU()
	}
	if len(c.Checks) == 0 {
		return fail("no [checks.<name>]")
	}
	for name, version := range map[string]string{"postgres": c.Services.Postgres, "redis": c.Services.Redis} {
		if meta.IsDefined("services", name) && !majorVersion.MatchString(version) {
			return fail("services.%s must be a major version, such as \"16\"", name)
		}
	}
	if meta.IsDefined("node") && !nodeVersion.MatchString(c.Node) {
		return fail("node must be a number, such as \"24\"")
	}
	if meta.IsDefined("bases") && len(c.Bases) == 0 {
		return fail("bases is empty")
	}
	if c.Base != "" && !c.covers(c.Base) {
		return fail("base %q isn't in bases", c.Base)
	}
	if !meta.IsDefined("merge", "method") {
		c.Merge.Method = "merge"
	}
	for _, method := range append(slices.Collect(maps.Values(c.Merge.Into)), c.Merge.Method) {
		if !slices.Contains([]string{"merge", "squash", "rebase"}, method) {
			return fail("%q isn't a merge method. Use merge, squash or rebase", method)
		}
	}
	if meta.IsDefined("setup") && strings.TrimSpace(c.Setup.Run) == "" {
		return fail("setup.run is empty")
	}
	if c.Setup.Timeout == 0 {
		c.Setup.Timeout = defaultTimeout
	}
	for name, k := range c.Checks {
		if !checkName.MatchString(name) || name == "setup" {
			return fail("%q can't be a check name", name)
		}
		if strings.TrimSpace(k.Run) == "" {
			return fail("checks.%s.run is empty", name)
		}
		if meta.IsDefined("checks", name, "bases") && len(k.Bases) == 0 {
			return fail("checks.%s.bases is empty", name)
		}
		if meta.IsDefined("checks", name, "shards") && k.Shards < 1 {
			return fail("checks.%s.shards must be 1 or more", name)
		}
		if k.Shards == 0 {
			k.Shards = 1
		}
		usesFiles := strings.Contains(k.Run, "{files}")
		if usesFiles != (k.Files != "") {
			return fail("checks.%s needs both files and {files} in run, or neither", name)
		}
		if k.Shards > 1 && !usesFiles && !strings.Contains(k.Run, "{shard}") {
			return fail("checks.%s has shards, so run needs {files} or {shard}", name)
		}
		if k.Timeout == 0 {
			k.Timeout = defaultTimeout
		}
		c.Checks[name] = k
	}
	return c, nil
}
