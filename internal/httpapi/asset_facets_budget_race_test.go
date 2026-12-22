//go:build race

package httpapi

import "time"

// Allow headroom under -race -coverpkg=./... CI runs which add ~5x overhead.
const assetFacets10kBudget = 1500 * time.Millisecond
