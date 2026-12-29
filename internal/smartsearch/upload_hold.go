package smartsearch

import "github.com/s3ntin3l8/branchdam/internal/uploadhold"

// WithUploadHold makes the worker start no new file while files are being
// uploaded (uploadhold); a file already being processed finishes.
func WithUploadHold(t *uploadhold.Tracker) Option { return func(w *Worker) { w.hold = t } }
