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

// noClobberModes drives the moves out of .trash/ down each path, one filesystem per mode.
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
// just before the move's first attempt: after restoreFromTrash's stats.
func stubNoClobber(guard *storage.Guard, noRenameat2 bool, linkErr error, race func()) *moveLog {
	ml := &moveLog{}
	ml.ops.RenameNoReplace = func(from, to string) error {
		if race != nil {
			race()
		}
		if noRenameat2 {
			return syscall.ENOSYS
		}
		return guard.RenameNoReplace(from, to)
	}
	if linkErr != nil {
		ml.ops.Link = func(string, string) error { return linkErr }
	}
	return ml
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
			ml := stubNoClobber(guard, mode.noRenameat2, mode.linkErr, func() {
				require.NoError(t, os.WriteFile(orig, []byte("new export"), 0o644))
			})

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
			ml := stubNoClobber(guard, mode.noRenameat2, mode.linkErr, nil)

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
			ml := stubNoClobber(guard, mode.noRenameat2, mode.linkErr, nil)
			require.NoError(t, os.WriteFile(orig, []byte("new save"), 0o644))
			// The move being undone took orig into .trash/.
			ml.record(orig, trash)

			ml.undo(guard, testLogger())

			requireContent(t, orig, "new save")
			requireContent(t, trash, "trashed bytes")
		})
	}
}
