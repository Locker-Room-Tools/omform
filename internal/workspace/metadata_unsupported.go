//go:build !darwin || !arm64 || !cgo

package workspace

import "golang.org/x/sys/unix"

const worktreeWrites = false

func plainFile(int, unix.Stat_t) bool { return false }

func noACL(int) bool { return false }
