package sync

import (
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/immich"
)

// defaultImmichExportPath is where exports are when immich.exportPath is unset.
const defaultImmichExportPath = "/storage/exports/immich"

// AssetAPI returns the running Immich client and the mapping from a branchDAM
// path to the path Immich knows the file by. configured reports whether an
// API URL and key are set; the client is nil while the worker is not running.
func (sv *Supervisor) AssetAPI() (client *immich.Client, immichPath func(string) (string, bool), configured bool) {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	p := sv.running
	configured = p.apiURL != "" && !strings.Contains(p.apiURL, "${") &&
		p.apiKey != "" && !strings.Contains(p.apiKey, "${")
	export := p.exportPath
	if export == "" {
		export = defaultImmichExportPath
	}
	prefix := p.libraryPathPrefix
	if prefix == "" {
		prefix = export
	}
	// The reverse of the people import's mapping.
	immichPath = func(local string) (string, bool) { return mapPeoplePath(local, export, prefix) }
	return sv.immichClient, immichPath, configured
}
