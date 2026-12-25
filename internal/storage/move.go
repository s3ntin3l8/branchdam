package storage

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
)

// MoveOps overrides the filesystem calls of MoveNoReplace. A nil func means
// the Guard's method, so the zero value is what production uses; the funcs are
// test seams.
type MoveOps struct {
	RenameNoReplace func(oldpath, newpath string) error
	Link            func(oldname, newname string) error
	Remove          func(path string) error
	// SkipLink leaves out the hardlink step, for a caller that has already
	// tried it or cannot have a move that leaves both names behind.
	SkipLink bool
}

// linkFallsBack reports whether a failed Link leaves another way to move the
// file. A taken destination and a guard refusal are final. Anything else is
// not: Guard.Link opens the source, so a file the server cannot open fails
// there although a rename would move it.
func linkFallsBack(err error) bool {
	return err != nil && !errors.Is(err, fs.ErrExist) && !isGuardRefusal(err)
}

// MoveNoReplace moves from to to unless to exists, failing with fs.ErrExist
// then. It is how a file moves to a path where a new export, upload or save
// may appear at any moment.
//
// Without renameat2 support (some network mounts) it hardlinks and drops the
// old name, which replaces nothing either. When the hardlink fails too (see
// linkFallsBack) it reserves the name exclusively and renames onto it. That
// last fallback is not atomic: a writer that replaces or writes into the empty
// reservation between those two steps loses its bytes. log may be nil.
func (g *Guard) MoveNoReplace(from, to string, log *slog.Logger, ops MoveOps) error {
	if ops.RenameNoReplace == nil {
		ops.RenameNoReplace = g.RenameNoReplace
	}
	if ops.Link == nil {
		ops.Link = g.Link
	}
	if ops.Remove == nil {
		ops.Remove = g.Remove
	}
	err := ops.RenameNoReplace(from, to)
	if !IsRenameNoReplaceUnsupported(err) {
		return err
	}
	if !ops.SkipLink {
		err := ops.Link(from, to)
		if err == nil {
			return dropLinkedSource(from, to, log, ops.Remove)
		}
		if !linkFallsBack(err) {
			return err
		}
	}
	return g.renameOntoReservation(from, to)
}

// dropLinkedSource removes from after from was linked as to, and only when
// both provably name one file: otherwise from may be the only copy left.
//
// Some mounts (sshfs, CIFS without server inode numbers) report two inodes for
// one file. Two names with the same size and mtime are therefore taken as a
// finished move that keeps from. Any other difference means to was replaced:
// fs.ErrExist.
//
// If from cannot be removed, the new name is dropped again so a retry does not
// find the path occupied by its own copy.
func dropLinkedSource(from, to string, log *slog.Logger, remove func(string) error) error {
	old, err := os.Lstat(from)
	if err != nil {
		return err
	}
	now, err := os.Lstat(to)
	switch {
	case err == nil && os.SameFile(old, now):
	case err == nil && now.Size() == old.Size() && now.ModTime().Equal(old.ModTime()):
		if log == nil {
			log = slog.Default()
		}
		log.Warn("move: hardlink reports a different inode; keeping the source copy",
			"source", from, "destination", to, "size", old.Size(), "mtime", old.ModTime())
		return nil
	default:
		return fmt.Errorf("%s was replaced after linking: %w", to, fs.ErrExist)
	}
	err = remove(from)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		// Already gone (purged, or a retransmitted NFS unlink): to now
		// holds the bytes.
		return nil
	}
	// Both names must still be the one file, or to is not ours to remove.
	old, oldErr := os.Lstat(from)
	now, nowErr := os.Lstat(to)
	if oldErr == nil && nowErr == nil && os.SameFile(old, now) {
		return errors.Join(err, remove(to))
	}
	return err
}

// renameOntoReservation claims to with an empty file, so the plain
// (overwriting) rename can only replace our own reservation.
func (g *Guard) renameOntoReservation(from, to string) error {
	reserved, err := g.CreateExcl(to, 0o644)
	if err != nil {
		return err
	}
	mine, statErr := reserved.Stat()
	err = errors.Join(statErr, reserved.Close())
	if err == nil {
		err = g.Rename(from, to)
	}
	if err != nil && statErr == nil {
		// Remove the reservation only while it is still our empty file.
		if now, lerr := os.Lstat(to); lerr == nil && now.Size() == 0 && os.SameFile(mine, now) {
			err = errors.Join(err, g.Remove(to))
		}
	}
	return err
}
