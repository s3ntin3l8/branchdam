package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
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
	// personNoneSentinel is the person filter that selects the assets
	// without a named person. Real names are trimmed and never start with
	// NUL; the list queries compare against char(0) || 'none'.
	personNoneSentinel = "\x00none"
)

// assetGroupBys mirrors ListAssetsInput.GroupBy's enum.
// person is not here: only /assets/groups takes it (buildAssetFilters
// rejects it, handleListAssetGroups handles it first).
var assetGroupBys = []string{"day", "month", "year", "place", "camera"}

func isDateGroup(groupBy string) bool {
	return groupBy == "day" || groupBy == "month" || groupBy == "year"
}

type assetGroupDTO struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Count int64  `json:"count"`
	// Offset is the position of the group's first asset in the list with
	// the same filters and groupBy. Omitted for person groups: an asset with
	// several people is in several groups, so no offset describes one;
	// load it with personId instead.
	Offset *int64 `json:"offset,omitempty"`
	// Place is a day group's most common "city, country"; omitted when none
	// of its assets has a location, and for every other groupBy.
	Place string `json:"place,omitempty"`
}

type ListAssetGroupsOutput struct {
	Body struct {
		Groups []assetGroupDTO `json:"groups"`
		// Truncated reports groups beyond the first maxAssetGroups.
		Truncated bool `json:"truncated,omitempty"`
		// Total is the number of distinct matching assets, sent for
		// groupBy=person, where an asset with several people is in several
		// groups and the counts add up to more.
		Total *int64 `json:"total,omitempty"`
	}
}

// handleListAssetGroups summarises the grouped asset list. It takes the
// list's own input and builds its filters the same way, so a new list filter
// applies here too; limit and offset are ignored.
func (s *Server) handleListAssetGroups(ctx context.Context, in *ListAssetsInput) (*ListAssetGroupsOutput, error) {
	if in.GroupBy == "" {
		return nil, huma.Error422UnprocessableEntity("groupBy is required")
	}
	if in.GroupBy == "person" {
		return s.listPersonGroups(ctx, in)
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
			g := assetGroupDTO{Key: noGroupKey, Label: noGroupKey, Offset: new(offset)}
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

// placeLabel is the group's "city, country" (shortPlace).
func placeLabel(r sqlcgen.CountAssetGroupsRow) string {
	return shortPlace(r.City, r.Country, r.CountryCode)
}

// listPersonGroups is groupBy=person: one group per named person who shows in
// a matching asset, most assets first, then name; key is the person id. The
// assets without a named person come last as "none". The groups overlap and
// have no offsets.
func (s *Server) listPersonGroups(ctx context.Context, in *ListAssetsInput) (*ListAssetGroupsOutput, error) {
	// The list's own filters, without a grouping: the sections are loaded
	// by person, in the list's order.
	if strings.TrimSpace(in.Smart) != "" || in.Sort == "relevance" {
		return nil, huma.Error422UnprocessableEntity("groupBy cannot be combined with smart search or a relevance sort")
	}
	listIn := *in
	listIn.GroupBy = ""
	f, _, err := s.prepareAssetSearch(ctx, &listIn)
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
	rows, err := s.db.Reader.CountAssetPersonGroups(ctx, string(raw))
	if err != nil {
		return nil, huma.Error500InternalServerError("group assets by person", err)
	}
	none, err := s.db.Reader.CountAssetsWithoutNamedPerson(ctx, string(raw))
	if err != nil {
		return nil, huma.Error500InternalServerError("group assets by person", err)
	}
	out := &ListAssetGroupsOutput{}
	out.Body.Groups = []assetGroupDTO{}
	out.Body.Total = new(int64(len(ids)))
	for _, r := range rows {
		if len(out.Body.Groups) == maxAssetGroups {
			out.Body.Truncated = true
			break
		}
		out.Body.Groups = append(out.Body.Groups, assetGroupDTO{
			Key: strconv.FormatInt(r.PersonID, 10), Label: r.PersonName, Count: r.NodeCount,
		})
	}
	if none > 0 && !out.Body.Truncated {
		out.Body.Groups = append(out.Body.Groups, assetGroupDTO{Key: noGroupKey, Label: noGroupKey, Count: none})
	}
	return out, nil
}

// applyPersonID narrows f to the person a personId names (see
// ListAssetsInput.PersonID). An id with no named person matches nothing.
func (s *Server) applyPersonID(ctx context.Context, personID string, f *assetFilters) error {
	personID = strings.TrimSpace(personID)
	switch personID {
	case "":
		return nil
	case noGroupKey:
		var err error
		f.person, err = encodeStringFilterJSON([]string{personNoneSentinel})
		return err
	}
	id, err := strconv.ParseInt(personID, 10, 64)
	if err != nil || id <= 0 {
		return huma.Error422UnprocessableEntity("personId must be a person id or none")
	}
	c, err := s.db.Reader.GetFaceCluster(ctx, id)
	switch {
	case errors.Is(err, sql.ErrNoRows) || (err == nil && (!c.PersonName.Valid || c.Hidden != 0)):
		// A forgotten, unnamed or hidden person tags nothing. A name that
		// cannot occur selects nothing.
		f.person, err = encodeStringFilterJSON([]string{"\x00no such person"})
		return err
	case err != nil:
		return huma.Error500InternalServerError("look up person", err)
	default:
		f.person, err = encodeStringFilterJSON([]string{c.PersonName.String})
		return err
	}
}
