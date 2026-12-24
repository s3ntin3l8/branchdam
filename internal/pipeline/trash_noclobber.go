package pipeline

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

// Test seams for renameNoClobber; production always uses the Guard methods.
// They are unsynchronized globals: a test that sets one must not be parallel.
var (
	trashRenameNoReplace = (*storage.Guard).RenameNoReplace
	trashLink            = (*storage.Guard).Link
	trashRemove          = (*storage.Guard).Remove
)

// renameNoClobber moves from to to unless to exists, failing with fs.ErrExist
// then. It is how trash.go moves a file back to a user-visible path, where a
// new export, upload or save may appear at any moment.
//
// Without renameat2 support (some network mounts) it hardlinks and drops the
// old name, which replaces nothing either. When the hardlink fails too (no
// hardlinks, or a source the server cannot open, which Guard.Link needs and a
// rename does not) it reserves the name exclusively and renames onto it. That
// last fallback is not atomic: a writer that replaces or writes into the empty
// reservation between those two steps loses its bytes.
func renameNoClobber(guard *storage.Guard, from, to string, log *slog.Logger) error {
	err := trashRenameNoReplace(guard, from, to)
	if !storage.IsRenameNoReplaceUnsupported(err) {
		return err
	}
	var readOnly *storage.ErrReadOnlyTier
	var unknown *storage.ErrUnknownLocation
	switch err := trashLink(guard, from, to); {
	case err == nil:
		return dropLinkedSource(guard, from, to, log)
	case errors.Is(err, fs.ErrExist), errors.As(err, &readOnly), errors.As(err, &unknown):
		return err
	}
	return renameOntoReservation(guard, from, to)
}

// dropLinkedSource removes from after from was linked as to, and only when
// both provably name one file: otherwise from may be the only copy left.
//
// Some mounts (sshfs, CIFS without server inode numbers) report two inodes for
// one file. Two names with the same size and mtime are therefore taken as a
// finished move that keeps from, which the trash retention purge collects
// later. Any other difference means to was replaced: fs.ErrExist.
//
// If from cannot be removed, the new name is dropped again so a retry does not
// find the path occupied by its own copy.
func dropLinkedSource(guard *storage.Guard, from, to string, log *slog.Logger) error {
	old, err := os.Lstat(from)
	if err != nil {
		return err
	}
	now, err := os.Lstat(to)
	switch {
	case err == nil && os.SameFile(old, now):
	case err == nil && now.Size() == old.Size() && now.ModTime().Equal(old.ModTime()):
		log.Warn("trash: hardlink reports a different inode; keeping the source copy",
			"source", from, "destination", to, "size", old.Size(), "mtime", old.ModTime())
		return nil
	default:
		return fmt.Errorf("%s was replaced after linking: %w", to, fs.ErrExist)
	}
	err = trashRemove(guard, from)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		// Already gone (purged, or a retransmitted NFS unlink): to now
		// holds the bytes.
		return nil
	}
	// Both names must still be the one file, or to is not ours to remove.
	old, oldErr := os.Lstat(from)
	now, nowErr := os.Lstat(to)
	if oldErr == nil && nowErr == nil && os.SameFile(old, now) {
		return errors.Join(err, trashRemove(guard, to))
	}
	return err
}

func renameOntoReservation(guard *storage.Guard, from, to string) error {
	reserved, err := guard.CreateExcl(to, 0o644)
	if err != nil {
		return err
	}
	mine, statErr := reserved.Stat()
	err = errors.Join(statErr, reserved.Close())
	if err == nil {
		err = guard.Rename(from, to)
	}
	if err != nil && statErr == nil {
		// Remove the reservation only while it is still our empty file.
		if now, lerr := os.Lstat(to); lerr == nil && now.Size() == 0 && os.SameFile(mine, now) {
			err = errors.Join(err, guard.Remove(to))
		}
	}
	return err
}
