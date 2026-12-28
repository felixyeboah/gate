//go:build !darwin

package main

import "context"

func copyTree(ctx context.Context, from, to string) error {
	_, err := output(ctx, "", "cp", "-a", "--reflink=auto", from, to)
	return err
}
