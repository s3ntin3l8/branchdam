package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
)

// --- /api/v1/assets/groups ---

const (
	maxAssetGroups = 5000
	maxTzOffsetMin = 840
	// noGroupKey is the key and label of the group without a value: no
	// capture time, no location or no camera. It is always last.
	noGroupKey = "none"
)

// assetGroupBys mirrors ListAssetsInput.GroupBy's enum.
var assetGroupBys = []string{"day", "month", "year", "place", "camera"}

func isDateGroup(groupBy string) bool {
	return groupBy == "day" || groupBy == "month" || groupBy == "year"
}

type assetGroupDTO struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int64  `json:"count"`
	// Offset is the position of the group's first asset in the list with
	// the same filters and groupBy.
	Offset int64 `json:"offset"`
	// Place is a day group's most common "city, country"; omitted when none
	// of its assets has a location, and for every other groupBy.
	Place string `json:"place,omitempty"`
}

type ListAssetGroupsOutput struct {
	Body struct {
		Groups []assetGroupDTO `json:"groups"`
		// Truncated reports groups beyond the first maxAssetGroups.
		Truncated bool `json:"truncated,omitempty"`
	}
}

// handleListAssetGroups summarises the grouped asset list. It takes the
// list's own input and builds its filters the same way, so a new list filter
// applies here too; limit and offset are ignored.
func (s *Server) handleListAssetGroups(ctx context.Context, in *ListAssetsInput) (*ListAssetGroupsOutput, error) {
	if in.GroupBy == "" {
		return nil, huma.Error422UnprocessableEntity("groupBy is required")
	}
	f, _, err := s.prepareAssetSearch(ctx, in)
	if err != nil {
		return nil, err
	}
	ids, err := s.listAssetIDs(ctx, f)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, huma.Error500InternalServerError("encode asset ids", err)
	}
	rows, err := s.db.Reader.CountAssetGroups(ctx, sqlcgen.CountAssetGroupsParams{
		Ids:         string(raw),
		GroupBy:     f.groupBy,
		TzSeconds:   f.tzOffsetSec,
		NewestFirst: isDateGroup(f.groupBy) && f.sortKey != "captured_asc",
	})
	if err != nil {
		return nil, huma.Error500InternalServerError("group assets", err)
	}
	out := &ListAssetGroupsOutput{}
	out.Body.Groups, out.Body.Truncated = foldAssetGroups(f.groupBy, rows)
	return out, nil
}

// foldAssetGroups turns the ordered rows into groups. A day spans one row
// per place; its count is their sum and its place the largest one's, the
// first in place order on a tie.
func foldAssetGroups(groupBy string, rows []sqlcgen.CountAssetGroupsRow) (groups []assetGroupDTO, truncated bool) {
	groups = []assetGroupDTO{}
	var offset, placeCount int64
	placeKeys := map[string]int{}
	for i, r := range rows {
		if i == 0 || r.GroupOrder != rows[i-1].GroupOrder {
			if len(groups) == maxAssetGroups {
				return groups, true
			}
			g := assetGroupDTO{Key: noGroupKey, Label: noGroupKey, Offset: offset}
			if r.GroupOrder != "" {
				switch groupBy {
				case "place":
					g.Key = uniqueKey(placeKeys, r.CountryCode+"/"+r.City)
					g.Label = placeLabel(r)
				case "camera":
					g.Key, g.Label = r.Camera, r.Camera
				default:
					g.Key, g.Label = r.GroupOrder, r.GroupOrder
				}
			}
			groups = append(groups, g)
			placeCount = 0
		}
		g := &groups[len(groups)-1]
		g.Count += r.NodeCount
		offset += r.NodeCount
		if groupBy == "day" && g.Key != noGroupKey && r.PlaceOrder != "" && r.NodeCount > placeCount {
			g.Place, placeCount = placeLabel(r), r.NodeCount
		}
	}
	return groups, false
}

// uniqueKey numbers a repeated key: "PT/Lisbon", then "PT/Lisbon~2". Place
// groups split on the stored names, so one code and city can repeat while old
// and new geocoder spellings sit side by side.
func uniqueKey(seen map[string]int, key string) string {
	seen[key]++
	if n := seen[key]; n > 1 {
		return fmt.Sprintf("%s~%d", key, n)
	}
	return key
}

// placeLabel is "city, country", leaving out a part the location lacks. A
// country without a name shows as its code.
func placeLabel(r sqlcgen.CountAssetGroupsRow) string {
	country := r.Country
	if country == "" {
		country = r.CountryCode
	}
	parts := slices.DeleteFunc([]string{r.City, country}, func(s string) bool { return s == "" })
	return strings.Join(parts, ", ")
}
