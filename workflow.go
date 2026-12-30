package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// workflow is the part of a GitHub Actions file that says what it tests.
type workflow struct {
	On   yaml.Node      `yaml:"on"`
	Env  map[string]any `yaml:"env"`
	Jobs map[string]struct {
		Env      map[string]any `yaml:"env"`
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
		Steps []struct {
			Run  string         `yaml:"run"`
			Uses string         `yaml:"uses"`
			With map[string]any `yaml:"with"`
			Env  map[string]any `yaml:"env"`
		} `yaml:"steps"`
	} `yaml:"jobs"`

	file string
}

// readWorkflows returns the ones that run for pull requests. Others deploy, or run on a schedule.
func readWorkflows(root string) ([]workflow, error) {
	var flows []workflow
	for _, pattern := range []string{"*.yml", "*.yaml"} {
		files, err := filepath.Glob(filepath.Join(root, ".github", "workflows", pattern))
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			w := workflow{file: filepath.Join(".github", "workflows", filepath.Base(file))}
			// A value of another type, such as an expression, only leaves its own key empty.
			var other *yaml.TypeError
			if err := yaml.Unmarshal(data, &w); err != nil && !errors.As(err, &other) {
				return nil, fmt.Errorf("%s: %w", w.file, err)
			}
			if triggers(w.On, "pull_request") {
				flows = append(flows, w)
			}
		}
	}
	return flows, nil
}

func triggers(on yaml.Node, event string) bool {
	if on.Kind == yaml.ScalarNode {
		return on.Value == event
	}
	for _, n := range on.Content {
		if n.Kind == yaml.ScalarNode && n.Value == event {
			return true
		}
	}
	return false
}

var (
	serviceImage = regexp.MustCompile(`(?:^|/)(postgres|postgis|pgvector|redis|valkey)(?:/\w+)?:(?:pg)?(\d+)`)
	postgresURL  = regexp.MustCompile(`^(postgres(?:ql)?(?:\+\w+)?)://[^/]*/[^/?]+(\?.*)?$`)
	redisURL     = regexp.MustCompile(`^redis://[^/]*(/\d*)?$`)
)

// addWorkflows takes over the services, their addresses and the Node version.
func (f *found) addWorkflows(root string, flows []workflow) {
	for _, w := range flows {
		envs := []map[string]any{w.Env}
		for _, name := range slices.Sorted(maps.Keys(w.Jobs)) {
			job := w.Jobs[name]
			envs = append(envs, job.Env)
			for _, s := range job.Services {
				m := serviceImage.FindStringSubmatch(s.Image)
				switch {
				case m == nil:
				case m[1] == "redis" || m[1] == "valkey":
					f.redis = newer(f.redis, m[2])
				default:
					f.postgres = newer(f.postgres, m[2])
				}
			}
			for _, step := range job.Steps {
				envs = append(envs, step.Env)
				version := strings.TrimPrefix(fmt.Sprint(step.With["node-version"]), "v")
				if f.usesNode && strings.HasPrefix(step.Uses, "actions/setup-node@") && nodeVersion.MatchString(version) &&
					!has(root, ".node-version") && !has(root, ".nvmrc") {
					f.node = newer(f.node, version)
				}
			}
		}
		for _, env := range envs {
			for k, v := range env {
				value := fmt.Sprint(v)
				if m := postgresURL.FindStringSubmatch(value); m != nil && f.postgres != "" {
					f.env[k] = m[1] + "://${PGUSER}@${PGHOST}:${PGPORT}/${PGDATABASE}" + m[2]
				} else if m := redisURL.FindStringSubmatch(value); m != nil && f.redis != "" {
					f.env[k] = "redis://${REDIS_HOST}:${REDIS_PORT}" + m[1]
				}
			}
		}
	}
}

// newer compares version numbers. As text, 9 would beat 16.
func newer(a, b string) string {
	if slices.Compare(numbers(a), numbers(b)) >= 0 {
		return a
	}
	return b
}

// reportWorkflows lists the commands and variables GitHub has that config doesn't, for someone to
// decide on.
func (g *gate) reportWorkflows(flows []workflow, config string) {
	var b strings.Builder
	for _, w := range flows {
		for _, name := range slices.Sorted(maps.Keys(w.Jobs)) {
			heading := fmt.Sprintf("\n  # %s, job %s\n", w.file, name)
			for _, step := range w.Jobs[name].Steps {
				run := strings.TrimSpace(step.Run)
				if run == "" || slices.Contains(configured(config), run) {
					continue
				}
				b.WriteString(heading + indent(run))
				heading = ""
			}
		}
	}
	if b.Len() > 0 {
		g.say("GitHub Actions also runs these on pull requests. Add the ones that check something or prepare for it:\n%s", b.String())
	}
	if names := missingEnv(flows, config); len(names) > 0 {
		g.say("GitHub Actions also sets these. If a check needs one, give it a test value in [env], never a real secret:\n\n  %s\n", strings.Join(names, "\n  "))
	}
}

func missingEnv(flows []workflow, config string) []string {
	c, _ := parseConfig(config) // empty if there's none
	missing := map[string]bool{}
	for _, w := range flows {
		envs := []map[string]any{w.Env}
		for _, job := range w.Jobs {
			envs = append(envs, job.Env)
			for _, step := range job.Steps {
				if step.Run != "" {
					envs = append(envs, step.Env)
				}
			}
		}
		for _, env := range envs {
			for name, value := range env {
				if _, ok := c.Env[name]; !ok {
					missing[name] = missing[name] || strings.Contains(fmt.Sprint(value), "secrets.")
				}
			}
		}
	}
	var names []string
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		if missing[name] {
			name += " (a secret there)"
		}
		names = append(names, name)
	}
	return names
}

func configured(text string) []string {
	if text == "" {
		return nil
	}
	c, err := parseConfig(text)
	if err != nil {
		return nil
	}
	runs := strings.Split(strings.TrimSpace(c.Setup.Run), "\n")
	for _, k := range c.Checks {
		runs = append(runs, k.Run, strings.Replace(k.Run, " run ", " ", 1))
	}
	return runs
}
