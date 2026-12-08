//go:build !linux

package storage

import "syscall"

func renameNoReplace(_, _ string) error {
	return syscall.ENOSYS
}
