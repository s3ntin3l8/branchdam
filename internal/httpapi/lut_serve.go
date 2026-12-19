package httpapi

import (
	"net/http"
	"os"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/thumbs"
)

// displayLutDTO names the display LUT the browser grades a node's video with.
type displayLutDTO struct {
	Profile string `json:"profile"`
	// Camera is the node's camera name; the LUT request passes it so the
	// camera's own LUT wins over the profile default.
	Camera string `json:"camera,omitempty"`
	// Etag is the LUT content hash, so a replaced LUT is fetched again.
	Etag string `json:"etag"`
}

// displayLutFor returns the LUT hint for a node of profile recorded by camera,
// or nil when no LUT applies (an unsupported profile, or none configured).
func (s *Server) displayLutFor(profile, camera string) *displayLutDTO {
	if s.thumbs == nil || profile == "" {
		return nil
	}
	if _, ok := thumbs.SupportedLUTProfile(profile); !ok {
		return nil
	}
	_, etag, ok := s.thumbs.ResolveLUT(profile, camera)
	if !ok {
		return nil
	}
	return &displayLutDTO{Profile: profile, Camera: camera, Etag: etag}
}

// handleGetLUT serves GET /api/v1/luts/{profile}?camera=<name>: the resolved
// .cube file (the camera's LUT, else the profile default), which the browser
// parses into a 3D texture to grade log footage. Registered on the mux because
// the body is a raw file, not JSON.
func (s *Server) handleGetLUT(w http.ResponseWriter, r *http.Request) {
	profile := r.PathValue("profile")
	if s.thumbs == nil {
		http.NotFound(w, r)
		return
	}
	if _, ok := thumbs.SupportedLUTProfile(profile); !ok {
		http.NotFound(w, r)
		return
	}
	camera := ""
	if raw := r.URL.Query().Get("camera"); raw != "" {
		c, err := thumbs.ValidateLUTCamera(raw)
		if err != nil {
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		camera = c
	}
	path, etag, ok := s.thumbs.ResolveLUT(profile, camera)
	if !ok {
		http.NotFound(w, r)
		return
	}
	quoted := `"` + etag + `"`
	w.Header().Set("ETag", quoted)
	w.Header().Set("Cache-Control", "private, no-cache")
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", time.Time{}, f)
}
