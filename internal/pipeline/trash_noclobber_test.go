package pipeline

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/storage"
)

const noClobberUUID = "018d3b2f-7630-7e50-9844-3d96e95924bb"

// noClobberModes drives renameNoClobber down its paths, one filesystem per mode.
var noClobberModes = []struct {
	name        string
	noRenameat2 bool
	linkErr     error
}{
	{name: "renameat2"},
	{name: "hardlink fallback", noRenameat2: true},
	{name: "reservation fallback", noRenameat2: true, linkErr: syscall.EPERM},
	// Guard.Link opens the source, so an unreadable trash copy fails there.
	{name: "unreadable source", noRenameat2: true, linkErr: fs.ErrPermission},
}

// stubNoClobber simulates the filesystem of one mode and runs race, if set,
// just before the move's first attempt: after restoreFromTrash's stats. The
// seams are package variables, so callers must not be parallel.
func stubNoClobber(t *testing.T, noRenameat2 bool, linkErr error, race func()) {
	t.Helper()
	realRename, realLink := trashRenameNoReplace, trashLink
	t.Cleanup(func() { trashRenameNoReplace, trashLink = realRename, realLink })
	trashRenameNoReplace = func(g *storage.Guard, from, to string) error {
		if race != nil {
			race()
		}
		if noRenameat2 {
			return syscall.ENOSYS
		}
		return realRename(g, from, to)
	}
	if linkErr != nil {
		trashLink = func(*storage.Guard, string, string) error { return linkErr }
	}
}

func seedTrashCopy(t *testing.T) (guard *storage.Guard, orig, trash string) {
	t.Helper()
	root := t.TempDir()
	orig = filepath.Join(root, "shot.jpg")
	trash = trashPathFor(root, "shot.jpg", noClobberUUID)
	require.NoError(t, os.MkdirAll(filepath.Dir(trash), 0o755))
	require.NoError(t, os.WriteFile(trash, []byte("trashed bytes"), 0o644))
	return newTrashTestGuard(t, root), orig, trash
}

func requireContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

func TestRestoreFromTrash_FileAppearingAfterStatIsNotOverwritten(t *testing.T) {
	for _, mode := range noClobberModes {
		t.Run(mode.name, func(t *testing.T) {
			guard, orig, trash := seedTrashCopy(t)
			stubNoClobber(t, mode.noRenameat2, mode.linkErr, func() {
				require.NoError(t, os.WriteFile(orig, []byte("new export"), 0o644))
			})
			ml := &moveLog{}

			err := restoreFromTrash(guard, orig, noClobberUUID, testLogger(), ml)

			require.ErrorIs(t, err, ErrAssetAlreadyExists)
			requireContent(t, orig, "new export")
			requireContent(t, trash, "trashed bytes")
			require.Empty(t, ml.moves)
		})
	}
}

func TestRestoreFromTrash_MovesOnEveryFallback(t *testing.T) {
	for _, mode := range noClobberModes {
		t.Run(mode.name, func(t *testing.T) {
			guard, orig, trash := seedTrashCopy(t)
			stubNoClobber(t, mode.noRenameat2, mode.linkErr, nil)
			ml := &moveLog{}

			require.NoError(t, restoreFromTrash(guard, orig, noClobberUUID, testLogger(), ml))

			requireContent(t, orig, "trashed bytes")
			require.NoFileExists(t, trash)
			require.Equal(t, []trashMove{{from: trash, to: orig}}, ml.moves)
		})
	}
}

func TestMoveLogUndo_DoesNotOverwriteFileAtOldPath(t *testing.T) {
	for _, mode := range noClobberModes {
		t.Run(mode.name, func(t *testing.T) {
			guard, orig, trash := seedTrashCopy(t)
			stubNoClobber(t, mode.noRenameat2, mode.linkErr, nil)
			require.NoError(t, os.WriteFile(orig, []byte("new save"), 0o644))
			// The move being undone took orig into .trash/.
			ml := &moveLog{}
			ml.record(orig, trash)

			ml.Undo(guard, testLogger())

			requireContent(t, orig, "new save")
			requireContent(t, trash, "trashed bytes")
		})
	}
}

func TestRenameNoClobber_GuardRefusalFromLinkIsNotRetried(t *testing.T) {
	guard, orig, trash := seedTrashCopy(t)
	stubNoClobber(t, true, &storage.ErrReadOnlyTier{Path: orig}, nil)

	var readOnly *storage.ErrReadOnlyTier
	require.ErrorAs(t, renameNoClobber(guard, trash, orig, testLogger()), &readOnly)

	require.NoFileExists(t, orig)
	requireContent(t, trash, "trashed bytes")
}

func TestDropLinkedSource_KeepsSourceWhenTargetWasReplaced(t *testing.T) {
	t.Parallel()
	guard, orig, trash := seedTrashCopy(t)
	require.NoError(t, os.WriteFile(orig, []byte("replacement"), 0o644))

	require.ErrorIs(t, dropLinkedSource(guard, trash, orig, testLogger()), fs.ErrExist)

	requireContent(t, orig, "replacement")
	requireContent(t, trash, "trashed bytes")
}

// Some mounts give a hardlink its own inode number. The move must neither be
// refused as a conflict nor delete the source without proof.
func TestRenameNoClobber_UnstableInodesKeepSource(t *testing.T) {
	guard, orig, trash := seedTrashCopy(t)
	stubNoClobber(t, true, nil, nil)
	trashLink = func(_ *storage.Guard, from, to string) error {
		info, err := os.Stat(from)
		require.NoError(t, err)
		data, err := os.ReadFile(from)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(to, data, 0o644))
		return os.Chtimes(to, info.ModTime(), info.ModTime())
	}

	require.NoError(t, restoreFromTrash(guard, orig, noClobberUUID, testLogger(), nil))

	requireContent(t, orig, "trashed bytes")
	requireContent(t, trash, "trashed bytes")
}

func TestDropLinkedSource_RemoveFailure(t *testing.T) {
	cases := []struct {
		name string
		// remove replaces the source removal.
		remove           func(t *testing.T, from, to string) error
		wantErr          error
		wantOrig         string
		wantTrashPresent bool
	}{
		{
			name: "source already gone keeps the target",
			remove: func(t *testing.T, from, _ string) error {
				require.NoError(t, os.Remove(from))
				return fs.ErrNotExist
			},
			wantOrig: "trashed bytes",
		},
		{
			name:             "refused removal drops the new name",
			remove:           func(*testing.T, string, string) error { return syscall.EBUSY },
			wantErr:          syscall.EBUSY,
			wantTrashPresent: true,
		},
		{
			name: "a file that replaced the target is kept",
			remove: func(t *testing.T, _, to string) error {
				require.NoError(t, os.Remove(to))
				require.NoError(t, os.WriteFile(to, []byte("new export"), 0o644))
				return syscall.EBUSY
			},
			wantErr:          syscall.EBUSY,
			wantOrig:         "new export",
			wantTrashPresent: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guard, orig, trash := seedTrashCopy(t)
			require.NoError(t, os.Link(trash, orig))
			realRemove := trashRemove
			t.Cleanup(func() { trashRemove = realRemove })
			trashRemove = func(g *storage.Guard, path string) error {
				if path == trash {
					return tc.remove(t, trash, orig)
				}
				return realRemove(g, path)
			}

			err := dropLinkedSource(guard, trash, orig, testLogger())

			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantOrig == "" {
				require.NoFileExists(t, orig)
			} else {
				requireContent(t, orig, tc.wantOrig)
			}
			if tc.wantTrashPresent {
				requireContent(t, trash, "trashed bytes")
			}
		})
	}
}
