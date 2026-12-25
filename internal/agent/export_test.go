package agent

import "github.com/s3ntin3l8/branchdam/internal/storage"

// WithRebaseResolveHook runs hook before every rebase target resolve, so a
// test can block it the way a stat on a stale mount blocks.
func WithRebaseResolveHook(hook func(path string)) DrainerOption {
	return func(d *Drainer) {
		d.resolveRebase = func(path string) (storage.Location, string, error) {
			hook(path)
			return resolveRebaseTarget(d.guard, path)
		}
	}
}
