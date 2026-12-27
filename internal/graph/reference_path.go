package graph

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

// MediaPathQuery asks which file a path written on another computer names.
type MediaPathQuery struct {
	Path     string
	Rewrites []config.PathRewrite
	// NoName stops the match at the path steps: the caller knows a file that
	// only shares the name is a different one.
	NoName bool
	// Eligible reports whether a node may be matched at all. An ineligible
	// node also does not make a name ambiguous.
	Eligible func(Node) bool
}

// ResolveMediaPath finds the file q.Path names, by the rules of
// resolveReferenceTarget: the exact path, the operator's rewrites, earlier
// paths, then the file name. A file with another extension never matches.
// byName reports that only the file name did.
func ResolveMediaPath(ctx context.Context, q MediaPathQuery, lookup Lookup) (node *Node, byName bool) {
	ext := filepath.Ext(strings.ReplaceAll(q.Path, "\\", "/"))
	return resolveReference(ctx, q.Path, "", 0, q.Rewrites, lookup, "resolve_snapshot", referenceOptions{
		noName: q.NoName,
		eligible: func(n Node) bool {
			return strings.EqualFold(filepath.Ext(n.FileName), ext) && (q.Eligible == nil || q.Eligible(n))
		},
	})
}
