package storage

import (
	"errors"
	"syscall"
)

// IsLinkUnsupported reports whether err indicates that the underlying
// filesystem does not support hard links (exFAT/FAT32, some SMB/FUSE mounts).
// Guard policy errors (read-only tier, unknown location) are excluded so
// callers never fall back to another write method on a refused location.
func IsLinkUnsupported(err error) bool {
	if err == nil || isGuardRefusal(err) {
		return false
	}
	return errors.Is(err, syscall.ENOTSUP) ||
		errors.Is(err, syscall.ENOSYS) ||
		errors.Is(err, syscall.EPERM)
}

// IsRenameNoReplaceUnsupported reports whether err indicates that the
// filesystem or OS does not support renameat2(RENAME_NOREPLACE). Guard policy
// errors are excluded so callers never fall back on a refused location.
func IsRenameNoReplaceUnsupported(err error) bool {
	if err == nil || isGuardRefusal(err) {
		return false
	}
	return errors.Is(err, syscall.ENOSYS) ||
		errors.Is(err, syscall.EINVAL) ||
		errors.Is(err, syscall.EOPNOTSUPP) ||
		errors.Is(err, syscall.ENOTSUP)
}

func isGuardRefusal(err error) bool {
	var roErr *ErrReadOnlyTier
	var unknownErr *ErrUnknownLocation
	return errors.As(err, &roErr) || errors.As(err, &unknownErr)
}
