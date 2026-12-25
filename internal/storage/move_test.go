package storage

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// moveModes drives MoveNoReplace down its paths, one filesystem per mode.
var moveModes = []struct {
	name        string
	noRenameat2 bool
	linkErr     error
}{
	{name: "renameat2"},
	{name: "hardlink fallback", noRenameat2: true},
	{name: "reservation fallback", noRenameat2: true, linkErr: syscall.EPERM},
	{name: "unreadable source", noRenameat2: true, linkErr: fs.ErrPermission},
}

func moveOps(noRenameat2 bool, linkErr error) MoveOps {
	var ops MoveOps
	if noRenameat2 {
		ops.RenameNoReplace = func(string, string) error { return syscall.ENOSYS }
	}
	if linkErr != nil {
		ops.Link = func(string, string) error { return linkErr }
	}
	return ops
}

func seedMove(t *testing.T) (guard *Guard, from, to string) {
	t.Helper()
	root := t.TempDir()
	from = filepath.Join(root, "from.bin")
	require.NoError(t, os.WriteFile(from, []byte("moved bytes"), 0o644))
	guard = NewGuard([]Location{{ID: 1, Name: "lib", RootPath: root, Tier: "TIER2_COLD"}})
	return guard, from, filepath.Join(root, "to.bin")
}

func requireBytes(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, want, string(got))
}

func TestMoveNoReplace(t *testing.T) {
	t.Parallel()
	for _, mode := range moveModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			guard, from, to := seedMove(t)
			require.NoError(t, guard.MoveNoReplace(from, to, nil, moveOps(mode.noRenameat2, mode.linkErr)))
			requireBytes(t, to, "moved bytes")
			require.NoFileExists(t, from)
		})
		t.Run(mode.name+" keeps an existing destination", func(t *testing.T) {
			t.Parallel()
			guard, from, to := seedMove(t)
			require.NoError(t, os.WriteFile(to, []byte("new export"), 0o644))
			err := guard.MoveNoReplace(from, to, nil, moveOps(mode.noRenameat2, mode.linkErr))
			require.ErrorIs(t, err, fs.ErrExist)
			requireBytes(t, to, "new export")
			requireBytes(t, from, "moved bytes")
		})
	}
}

func TestMoveNoReplace_GuardRefusalFromLinkIsNotRetried(t *testing.T) {
	t.Parallel()
	guard, from, to := seedMove(t)
	var readOnly *ErrReadOnlyTier
	require.ErrorAs(t, guard.MoveNoReplace(from, to, nil, moveOps(true, &ErrReadOnlyTier{Path: to})), &readOnly)
	require.NoFileExists(t, to)
	requireBytes(t, from, "moved bytes")
}

func TestDropLinkedSource_KeepsSourceWhenTargetWasReplaced(t *testing.T) {
	t.Parallel()
	guard, from, to := seedMove(t)
	require.NoError(t, os.WriteFile(to, []byte("a longer replacement"), 0o644))

	require.ErrorIs(t, dropLinkedSource(from, to, nil, guard.Remove), fs.ErrExist)

	requireBytes(t, to, "a longer replacement")
	requireBytes(t, from, "moved bytes")
}

// Some mounts give a hardlink its own inode number. The move must neither be
// refused as a conflict nor delete the source without proof.
func TestMoveNoReplace_UnstableInodesKeepSource(t *testing.T) {
	t.Parallel()
	guard, from, to := seedMove(t)
	ops := moveOps(true, nil)
	ops.Link = func(from, to string) error {
		info, err := os.Stat(from)
		require.NoError(t, err)
		data, err := os.ReadFile(from)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(to, data, 0o644))
		return os.Chtimes(to, info.ModTime(), info.ModTime())
	}

	require.NoError(t, guard.MoveNoReplace(from, to, nil, ops))

	requireBytes(t, to, "moved bytes")
	requireBytes(t, from, "moved bytes")
}

func TestDropLinkedSource_RemoveFailure(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// remove replaces the source removal.
		remove          func(t *testing.T, from, to string) error
		wantErr         error
		wantTo          string
		wantFromPresent bool
	}{
		{
			name: "source already gone keeps the target",
			remove: func(t *testing.T, from, _ string) error {
				require.NoError(t, os.Remove(from))
				return fs.ErrNotExist
			},
			wantTo: "moved bytes",
		},
		{
			name:            "refused removal drops the new name",
			remove:          func(*testing.T, string, string) error { return syscall.EBUSY },
			wantErr:         syscall.EBUSY,
			wantFromPresent: true,
		},
		{
			name: "a file that replaced the target is kept",
			remove: func(t *testing.T, _, to string) error {
				require.NoError(t, os.Remove(to))
				require.NoError(t, os.WriteFile(to, []byte("new export"), 0o644))
				return syscall.EBUSY
			},
			wantErr:         syscall.EBUSY,
			wantTo:          "new export",
			wantFromPresent: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			guard, from, to := seedMove(t)
			require.NoError(t, os.Link(from, to))

			err := dropLinkedSource(from, to, nil, func(path string) error {
				if path == from {
					return tc.remove(t, from, to)
				}
				return guard.Remove(path)
			})

			require.ErrorIs(t, err, tc.wantErr)
			if tc.wantTo == "" {
				require.NoFileExists(t, to)
			} else {
				requireBytes(t, to, tc.wantTo)
			}
			if tc.wantFromPresent {
				requireBytes(t, from, "moved bytes")
			}
		})
	}
}
