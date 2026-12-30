//go:build !darwin

package main

func stayAwake() (func(), error) { return func() {}, nil }
