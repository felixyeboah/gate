package main

import (
	"context"

	"golang.org/x/sys/unix"
)

// copyTree copies a folder. On APFS the copy shares its data with the original until either changes,
// so even a large node_modules takes seconds.
func copyTree(ctx context.Context, from, to string) error {
	if unix.Clonefile(from, to, unix.CLONE_NOFOLLOW) == nil {
		return nil
	}
	if err := removeAll(to); err != nil {
		return err
	}
	_, err := output(ctx, "", "cp", "-Rp", from, to)
	return err
}
