package httpapi

import (
	"errors"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/tusupload"
)

const (
	// freeSpaceTTL is how long a location's disk figures are reused. The
	// handshake runs on every device sync, and statfs on a network mount can
	// be slow, so the figures are read at most this often per location.
	freeSpaceTTL = 30 * time.Second

	// tusFreeSpaceMargin is kept free beyond a new resumable upload's
	// declared length: the indexer, thumbnails and other uploads write to the
	// same volume while it transfers. A flat 1 GiB, not a percentage, so the
	// margin does not scale up on a multi-terabyte archive.
	tusFreeSpaceMargin uint64 = 1 << 30
)

// errTUSStorageFull is what a tus create or write answers when the disk is
// full: 507 with the stable STORAGE_FULL code.
var errTUSStorageFull = tusupload.ErrStorageFull

// isStorageFull reports whether err is the filesystem running out of space or
// quota, wherever in the upload write path it surfaced.
func isStorageFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// lowSpaceThreshold reports whether free/total is below the "low space"
// line used everywhere the server judges a disk: under 10% free or under
// 20 GiB. critical is the stricter line: under 5% or under 5 GiB. Storage
// health's per-device scratch figures use the same numbers.
func lowSpaceThreshold(free, total uint64) (low, critical bool) {
	if total == 0 {
		return false, false
	}
	ratio := float64(free) / float64(total)
	const gib = uint64(1) << 30
	if ratio < 0.05 || free < 5*gib {
		return true, true
	}
	if ratio < 0.10 || free < 20*gib {
		return true, false
	}
	return false, false
}

type freeSpaceEntry struct {
	free, total uint64
	at          time.Time
}

// freeSpaceCache memoizes disk figures per root path. The TTL is a duration,
// so it runs on clock.Real(): a frozen demo clock must not pin it forever.
type freeSpaceCache struct {
	mu      sync.Mutex
	entries map[string]freeSpaceEntry
}

// freeSpace returns the free and total bytes of the filesystem holding path,
// served from the cache for up to freeSpaceTTL. Errors are not cached.
func (s *Server) freeSpace(path string) (free, total uint64, err error) {
	c := &s.freeSpaceCache
	now := clock.Real()
	c.mu.Lock()
	if e, ok := c.entries[path]; ok && now.Sub(e.at) < freeSpaceTTL {
		c.mu.Unlock()
		return e.free, e.total, nil
	}
	c.mu.Unlock()

	read := s.diskUsage
	if read == nil {
		read = statfsUsage
	}
	free, total, err = read(path)
	if err != nil {
		return 0, 0, err
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]freeSpaceEntry)
	}
	c.entries[path] = freeSpaceEntry{free: free, total: total, at: now}
	c.mu.Unlock()
	return free, total, nil
}

// statfsUsage reads path's disk figures through the bounded statfs the
// storage-health route uses, so a wedged mount cannot hang a handshake.
func statfsUsage(path string) (free, total uint64, err error) {
	st, err := statfsWithTimeoutFn(unix.Statfs, path, statfsTimeout)
	if err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return st.Bavail * bsize, st.Blocks * bsize, nil
}

// exceedsFreeSpace reports whether size bytes, plus tusFreeSpaceMargin, do
// not fit on the volume holding root. A volume that cannot be read (a virtual
// location, a mount that timed out) never blocks: the write path still
// answers STORAGE_FULL if the disk really is full.
func (s *Server) exceedsFreeSpace(size int64, root string) bool {
	if size <= 0 {
		return false
	}
	free, _, err := s.freeSpace(root)
	if err != nil {
		return false
	}
	return uint64(size)+tusFreeSpaceMargin > free
}

// exceedsTUSFreeSpace applies exceedsFreeSpace to the archive root and the
// /data staging root. When both sit on one device (single-volume layouts)
// finalisation holds the staged copy and the archive copy at once, so the
// upload needs twice its size there. A stat failure counts as "different
// devices" and keeps the fail-open behaviour.
func (s *Server) exceedsTUSFreeSpace(size int64, archiveRoot string) bool {
	if s.tus == nil {
		return s.exceedsFreeSpace(size, archiveRoot)
	}
	stagingRoot := s.tus.Root()
	same := s.sameVolume
	if same == nil {
		same = sameDevice
	}
	if same(archiveRoot, stagingRoot) {
		return s.exceedsFreeSpace(size*2, archiveRoot)
	}
	return s.exceedsFreeSpace(size, archiveRoot) || s.exceedsFreeSpace(size, stagingRoot)
}

func sameDevice(a, b string) bool {
	var sa, sb unix.Stat_t
	if unix.Stat(a, &sa) != nil || unix.Stat(b, &sb) != nil {
		return false
	}
	return sa.Dev == sb.Dev
}
