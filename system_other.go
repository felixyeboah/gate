//go:build !darwin

package main

// Many Linux machines have no other UTF-8 locale.
const utf8 = "C.UTF-8"

func stayAwake() (func(), error) { return func() {}, nil }
