package main

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

var loadEvery = 5 * time.Second

// From this share of the machine on, other work may be why a check ran out of time.
const heavyLoad = 0.3

// Swapped in tests. LC_ALL keeps the decimal point a point.
var listProcesses = func() string {
	ctx, cancel := context.WithTimeout(context.Background(), loadEvery)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,pcpu=,comm=")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// sample is the share of the machine's processor that each program other than gate's was using.
type sample struct {
	at    time.Time
	usage map[string]float64
}

// watchLoad measures other work until the returned func is called, which hands over the samples.
func watchLoad() (stop func() []sample) {
	var samples []sample
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		groups := map[int]bool{}
		tick := time.NewTicker(loadEvery)
		defer tick.Stop()
		for {
			at := time.Now()
			if list := listProcesses(); list != "" {
				samples = append(samples, sample{at, otherWork(list, os.Getpid(), groups, runtime.NumCPU())})
			}
			select {
			case <-quit:
				return
			case <-tick.C:
			}
		}
	}()
	return func() []sample {
		close(quit)
		<-done
		return samples
	}
}

type process struct {
	pid, parent, group int
	cpu                float64
	name               string
}

// otherWork adds up by program what didn't come from self. A process whose parent has ended no
// longer leads back to gate, so groups remembers the process groups gate's own have been in.
func otherWork(list string, self int, groups map[int]bool, cpus int) map[string]float64 {
	var all []process
	for line := range strings.Lines(list) {
		if p, ok := parseProcess(line); ok {
			all = append(all, p)
		}
	}
	ours := map[int]bool{self: true}
	selfGroup := 0
	for _, p := range all {
		if p.pid == self {
			selfGroup = p.group
		}
	}
	for grew := true; grew; {
		grew = false
		for _, p := range all {
			if ours[p.pid] || !ours[p.parent] && !groups[p.group] {
				continue
			}
			ours[p.pid], grew = true, true
			if p.group != selfGroup { // gate shares its own with whatever started it
				groups[p.group] = true
			}
		}
	}
	usage := map[string]float64{}
	for _, p := range all {
		if !ours[p.pid] {
			usage[p.name] += p.cpu / 100 / float64(cpus)
		}
	}
	return usage
}

func parseProcess(line string) (p process, ok bool) {
	f := strings.Fields(line)
	if len(f) < 5 {
		return p, false
	}
	var errs [4]error
	p.pid, errs[0] = strconv.Atoi(f[0])
	p.parent, errs[1] = strconv.Atoi(f[1])
	p.group, errs[2] = strconv.Atoi(f[2])
	p.cpu, errs[3] = strconv.ParseFloat(f[3], 64)
	p.name = filepath.Base(strings.Join(f[4:], " "))
	return p, errs == [4]error{}
}

// overload says what else was using the machine while a check failed, or "" if that was little.
func overload(steps []*step, samples []sample) string {
	var worst float64
	var programs map[string]float64
	for _, s := range steps {
		if s.started.IsZero() || s.state == passed {
			continue
		}
		total, usage, n := 0.0, map[string]float64{}, 0
		for _, m := range samples {
			if m.at.Before(s.started) || m.at.After(s.started.Add(s.took)) {
				continue
			}
			n++
			for name, share := range m.usage {
				usage[name] += share
				total += share
			}
		}
		if n == 0 {
			continue
		}
		if mean := total / float64(n); mean > worst {
			worst, programs = mean, usage
		}
	}
	if worst < heavyLoad {
		return ""
	}
	names := slices.SortedFunc(maps.Keys(programs), func(a, b string) int {
		if programs[a] != programs[b] {
			if programs[a] > programs[b] {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	return fmt.Sprintf("other work was using %.0f%% of this machine's processor, most of all %s. "+
		"If a check ran out of time, run gate again when it's quieter",
		min(worst, 1)*100, strings.Join(names[:min(2, len(names))], " and "))
}
