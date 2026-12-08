package pipeline

import "sync"

// FileRewriteLock keeps the server's own writers and an archive re-path apart.
// Whoever writes a file next to, or into, a path it read from a node row holds
// the read side from reading the row until the write is done; the re-path
// holds the write side while it moves one group. It is not reentrant.
var FileRewriteLock sync.RWMutex
