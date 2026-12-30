package main

import (
	"os"
	"os/exec"
	"strconv"
)

// Every Mac has this one.
const utf8 = "en_US.UTF-8"

// stayAwake stops the Mac from going to sleep on its own until the returned func is called. If gate
// is killed, caffeinate notices and ends too.
func stayAwake() (func(), error) {
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {
		cmd.Process.Kill()
		cmd.Wait()
	}, nil
}
