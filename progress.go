package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// How often to say what's running when the output isn't a terminal.
var progressEvery = time.Minute

const clearLine = "\r\033[K"

// terminalWidth returns how to ask for the width of the terminal, or nil if out isn't one.
func terminalWidth(out io.Writer) func() int {
	f, ok := out.(*os.File)
	if !ok {
		return nil
	}
	width := func() int {
		size, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
		if err != nil {
			return 0
		}
		return int(size.Col)
	}
	if width() == 0 {
		return nil
	}
	return width
}

// watch keeps saying what's running until the returned func is called: on one line that updates in
// place in a terminal, and now and then as a new line anywhere else.
func (g *gate) watch(steps []*step) (stop func()) {
	every, start := progressEvery, time.Now()
	if g.width != nil {
		every = time.Second
		g.mu.Lock()
		g.steps, g.since = steps, start
		g.mu.Unlock()
	}
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-quit:
				return
			case <-tick.C:
			}
			g.mu.Lock()
			if g.width != nil {
				g.draw()
			} else if line := running(steps, time.Since(start)); line != "" {
				fmt.Fprintln(g.out, line)
			}
			g.mu.Unlock()
		}
	}()
	return func() {
		close(quit)
		<-done
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.steps != nil {
			fmt.Fprint(g.out, clearLine)
			g.steps = nil
		}
	}
}

// draw writes the terminal's line over the last one. The caller holds the lock.
func (g *gate) draw() {
	fmt.Fprint(g.out, clearLine+fit(running(g.steps, time.Since(g.since)), g.width()-1))
}

// running describes the steps under way. The caller holds the lock.
func running(steps []*step, soFar time.Duration) string {
	var now []string
	waiting := 0
	for _, s := range steps {
		switch {
		case s.started.IsZero():
			waiting++
		case !s.ended:
			now = append(now, s.name+" "+time.Since(s.started).Round(time.Second).String())
		}
	}
	if len(now) == 0 {
		return ""
	}
	line := fmt.Sprintf("  … %s  %s", soFar.Round(time.Second), strings.Join(now, ", "))
	if waiting > 0 {
		line += fmt.Sprintf(", %d waiting", waiting)
	}
	return line
}

// fit cuts a line to the terminal's width: a wrapped line can't be cleared.
func fit(line string, width int) string {
	r := []rune(line)
	if len(r) <= width {
		return line
	}
	return string(r[:max(0, width-1)]) + "…"
}
