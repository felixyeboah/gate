package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var nodeVersion = regexp.MustCompile(`^v?(\d+(?:\.\d+){0,2})$`)

// wantedNode reads the version a repo already declares. gate.toml is for repos where such a file
// would also change what their host builds with.
func wantedNode(src, configured string) (string, error) {
	for _, name := range []string{".node-version", ".nvmrc"} {
		data, err := os.ReadFile(filepath.Join(src, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		text := strings.TrimSpace(string(data))
		m := nodeVersion.FindStringSubmatch(text)
		if m == nil {
			return "", fmt.Errorf("%s says %q. gate needs a number, such as 24", name, text)
		}
		if configured != "" {
			return "", fmt.Errorf("%s and %s both set the Node version. Keep one", configFile, name)
		}
		return m[1], nil
	}
	return strings.TrimPrefix(configured, "v"), nil
}

// findNode returns the folder and version of the newest installed Node that fits.
func findNode(want string) (dir, version string, err error) {
	home := os.Getenv("HOME")
	nvm := os.Getenv("NVM_DIR")
	if nvm == "" {
		nvm = filepath.Join(home, ".nvm")
	}
	var dirs []string
	for _, pattern := range []string{
		nvm + "/versions/node/*/bin",
		home + "/Library/Application Support/fnm/node-versions/*/installation/bin",
		home + "/.local/share/fnm/node-versions/*/installation/bin",
		home + "/.local/share/mise/installs/node/*/bin",
		"/opt/homebrew/opt/node@*/bin",
		"/usr/local/opt/node@*/bin",
	} {
		found, _ := filepath.Glob(pattern)
		dirs = append(dirs, found...)
	}
	dirs = append(dirs, filepath.SplitList(os.Getenv("PATH"))...)
	for _, d := range dirs {
		// Ask each one: a folder's name can be an alias or out of date.
		out, err := exec.Command(filepath.Join(d, "node"), "--version").Output()
		if err != nil {
			continue
		}
		v := strings.TrimPrefix(strings.TrimSpace(string(out)), "v")
		if fits(v, want) && (version == "" || slices.Compare(numbers(v), numbers(version)) > 0) {
			dir, version = d, v
		}
	}
	if version == "" {
		return "", "", fmt.Errorf("Node %s isn't installed: nvm install %s", want, want)
	}
	return dir, version, nil
}

// fits says whether 24.1.0 is a 24 or a 24.1. It isn't a 2 or a 24.10.
func fits(version, want string) bool {
	return version == want || strings.HasPrefix(version, want+".")
}

func numbers(version string) []int {
	var list []int
	for _, part := range strings.Split(version, ".") {
		n, _ := strconv.Atoi(part)
		list = append(list, n)
	}
	return list
}
