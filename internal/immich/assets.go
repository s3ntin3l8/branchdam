package immich

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ErrCopyUnsupported means this Immich version has no asset copy route.
var ErrCopyUnsupported = errors.New("immich: this version cannot copy between assets")

// FindAssetByPath returns the id of the asset at originalPath, preferring one
// of the configured library. With includeTrashed a trashed asset counts when
// there is no other. Needs the asset.read permission.
func (c *Client) FindAssetByPath(ctx context.Context, originalPath string, includeTrashed bool) (string, bool, error) {
	var best string
	bestRank := 0
	for page := 1; ; page++ {
		payload, err := json.Marshal(struct {
			OriginalPath string `json:"originalPath"`
			WithDeleted  bool   `json:"withDeleted"`
			Page         int    `json:"page"`
			Size         int    `json:"size"`
		}{originalPath, includeTrashed, page, 250})
		if err != nil {
			return "", false, err
		}
		var result struct {
			Assets struct {
				Items []struct {
					ID           string `json:"id"`
					OriginalPath string `json:"originalPath"`
					LibraryID    string `json:"libraryId"`
					IsTrashed    bool   `json:"isTrashed"`
				} `json:"items"`
				NextPage string `json:"nextPage"`
			} `json:"assets"`
		}
		if err := c.requestJSON(ctx, http.MethodPost, "/api/search/metadata", payload, &result); err != nil {
			return "", false, err
		}
		for _, a := range result.Assets.Items {
			// Immich matches a part of the path.
			if a.OriginalPath != originalPath || (a.IsTrashed && !includeTrashed) {
				continue
			}
			rank := 1
			if !a.IsTrashed {
				rank += 2
			}
			if a.LibraryID == c.libraryID {
				rank++
			}
			if rank > bestRank {
				best, bestRank = a.ID, rank
			}
		}
		if result.Assets.NextPage == "" {
			return best, best != "", nil
		}
		if next, err := strconv.Atoi(result.Assets.NextPage); err != nil || next != page+1 {
			return "", false, fmt.Errorf("immich: invalid next page %q", result.Assets.NextPage)
		}
	}
}

// AssetStacked reports whether the asset is in a stack.
func (c *Client) AssetStacked(ctx context.Context, id string) (bool, error) {
	var result struct {
		Stack *struct{} `json:"stack"`
	}
	err := c.requestJSON(ctx, http.MethodGet, "/api/assets/"+url.PathEscape(id), nil, &result)
	return result.Stack != nil, err
}

// CopyAsset copies albums, the favourite and shared links from sourceID to
// targetID, and with stack the stack. Needs the asset.copy permission.
//
// It makes exactly one attempt: repeating a copy with stack true deletes the
// whole stack, so the caller reads AssetStacked before every attempt. The
// sidecar is never copied, as Immich would write into the exports folder.
func (c *Client) CopyAsset(ctx context.Context, sourceID, targetID string, stack bool) error {
	if c.err != nil {
		return c.err
	}
	payload, err := json.Marshal(struct {
		SourceID    string `json:"sourceId"`
		TargetID    string `json:"targetId"`
		Albums      bool   `json:"albums"`
		Favorite    bool   `json:"favorite"`
		SharedLinks bool   `json:"sharedLinks"`
		Sidecar     bool   `json:"sidecar"`
		Stack       bool   `json:"stack"`
	}{sourceID, targetID, true, true, true, false, stack})
	if err != nil {
		return err
	}
	err = c.jsonOnce(ctx, http.MethodPut, "/api/assets/copy", payload, nil)
	var httpErr *ErrImmichHTTP
	if errors.As(err, &httpErr) && routeMissing(httpErr) {
		return ErrCopyUnsupported
	}
	return err
}

// routeMissing recognises a server without PUT /api/assets/copy by what it
// answers: a status alone can come from a proxy. Such a version still routes
// PUT /api/assets/{id}, so it can also say that the id "copy" is not a UUID.
func routeMissing(err *ErrImmichHTTP) bool {
	switch err.Status {
	case http.StatusNotFound:
		return strings.Contains(err.Body, "Cannot PUT /api/assets/copy")
	case http.StatusBadRequest:
		return strings.Contains(err.Body, `"id must be a UUID`)
	}
	return false
}
