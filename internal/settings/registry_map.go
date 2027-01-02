package settings

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

var mapFields = []Field{
	{
		Key:      "map.enabled",
		Type:     KindBool,
		Label:    "Enable Map View",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.Enabled },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.Enabled = v.(bool); return nil },
		Editable: true,
		Doc:      "Show the Map view in the web UI and permit the configured tile host in Content-Security-Policy.",
	},
	{
		Key:      "map.tileUrl",
		Type:     KindString,
		Label:    "Tile URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.TileURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.TileURL = v.(string); return nil },
		Validate: validateMapTileURL,
		Editable: true,
		Doc:      "HTTPS raster tile URL template containing {z}, {x}, and {y} placeholders. The host may contain {s} for a tile subdomain (a to d), e.g. https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png.",
	},
	{
		Key:      "map.tileUrlDark",
		Type:     KindString,
		Label:    "Dark theme tile URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.TileURLDark },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.TileURLDark = v.(string); return nil },
		Validate: validateMapTileURLDark,
		Editable: true,
		Doc:      "Optional tile URL template used instead of the Tile URL while the web UI is in dark theme. Same format as the Tile URL; leave empty to use the Tile URL in both themes.",
	},
	{
		Key:      "map.renderer",
		Type:     KindString,
		Label:    "Map renderer",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.Renderer },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.Renderer = v.(string); return nil },
		Validate: oneOf("raster", "vector", "mapbox"),
		Editable: true,
		Doc:      "`vector` draws the Map page, the flight path and the location maps with MapLibre GL (tilted 3D buildings) from the style below; `mapbox` does the same with Mapbox GL, a public access token and a mapbox:// style. Browsers without WebGL, and `mapbox` without a token, fall back to raster.",
	},
	{
		Key:      "map.styleUrl",
		Type:     KindString,
		Label:    "Vector style URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.StyleURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.StyleURL = v.(string); return nil },
		Validate: validateMapStyleURL,
		Editable: true,
		Doc:      "HTTPS URL of a MapLibre style JSON used by the vector renderer, e.g. https://tiles.openfreemap.org/styles/liberty (no token needed). Its origin is allowed in Content-Security-Policy connect-src and img-src.",
	},
	{
		Key:      "map.terrainUrl",
		Type:     KindString,
		Label:    "Terrain tile URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.TerrainURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.TerrainURL = v.(string); return nil },
		Validate: validateMapTerrainURL,
		Editable: true,
		Doc:      "HTTPS raster-DEM tile URL template in Terrarium encoding, with {z}, {x} and {y} placeholders, e.g. https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png (free, no key). With the vector renderer, the 3D toggle draws hills and mountains as relief and a drone flight path at its real height. Leave empty to turn terrain off. Its origin is allowed in Content-Security-Policy connect-src and img-src.",
	},
	{
		Key:      "map.mapboxToken",
		Type:     KindString,
		Label:    "Mapbox access token",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.MapboxToken },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.MapboxToken = v.(string); return nil },
		Validate: validateMapboxToken,
		Editable: true,
		Doc:      "Public Mapbox access token (pk.…) for the `mapbox` renderer, from mapbox.com → Access tokens; limit it to this site's URL in your Mapbox account. It is sent to every browser, so a secret token (sk.…) is refused. Empty: the `mapbox` renderer falls back to the raster map.",
	},
	{
		Key:      "map.mapboxStyleUrl",
		Type:     KindString,
		Label:    "Mapbox style URL",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.MapboxStyleURL },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.MapboxStyleURL = v.(string); return nil },
		Validate: validateMapboxStyleURL,
		Editable: true,
		Doc:      "Mapbox style for the `mapbox` renderer as mapbox://styles/USER/ID, e.g. mapbox://styles/mapbox/standard (3D landmark buildings) or mapbox://styles/mapbox/outdoors-v12.",
	},
	{
		Key:      "map.threeD",
		Type:     KindBool,
		Label:    "3D buildings & terrain",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.ThreeD },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.ThreeD = v.(bool); return nil },
		Editable: true,
		Doc:      "Show the \"3D\" tilt button on the vector maps (Map page, flight path, location maps). Off keeps them flat: no tilt and no terrain tiles are requested. Has no effect with the raster renderer.",
	},
	{
		Key:      "map.attribution",
		Type:     KindString,
		Label:    "Attribution",
		Group:    "Map",
		Apply:    ApplyLive,
		Get:      func(cfg *config.Config) any { return cfg.Map.Attribution },
		Set:      func(cfg *config.Config, v any) error { cfg.Map.Attribution = v.(string); return nil },
		Validate: validateMapAttribution,
		Editable: true,
		Doc:      "Attribution text displayed on the map.",
	},
}

// validateMapAttribution rejects HTML angle brackets because Leaflet renders
// map attribution via innerHTML. Plain text (including empty string) is allowed.
func validateMapAttribution(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.ContainsAny(s, "<>") {
		return fmt.Errorf("must not contain HTML angle brackets (< or >)")
	}
	return nil
}

var (
	mapboxTokenRE    = regexp.MustCompile(`^pk\.[A-Za-z0-9_.-]+$`)
	mapboxStyleURLRE = regexp.MustCompile(`^mapbox://styles/[A-Za-z0-9_-]+/[A-Za-z0-9_-]+$`)
)

// validateMapboxToken accepts "" (unset) or a public pk. token. The token is
// sent to every browser, so a secret sk. token is refused by name.
func validateMapboxToken(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "sk.") {
		return errors.New("Use a public token (pk.…); a secret token would be exposed to every browser.") //nolint:staticcheck // the message is the user-facing copy
	}
	if !mapboxTokenRE.MatchString(s) {
		return fmt.Errorf("must be a public Mapbox token starting with pk. and containing no whitespace")
	}
	return nil
}

// validateMapboxStyleURL accepts only mapbox://styles/USER/ID.
func validateMapboxStyleURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if !mapboxStyleURLRE.MatchString(s) {
		return fmt.Errorf("must look like mapbox://styles/USER/ID")
	}
	return nil
}

func validateMapTileURL(v any) error { return validateTileTemplate(v, false) }

// validateMapTileURLDark is validateMapTileURL that also accepts "" (unset).
func validateMapTileURLDark(v any) error { return validateTileTemplate(v, true) }

// validateMapTerrainURL accepts "" (terrain off) or an https:// tile template
// with {z}, {x} and {y} and no other placeholder (not even a host {s}: the
// CSP names one origin).
func validateMapTerrainURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if s == "" {
		return nil
	}
	if strings.Contains(s, "{s}") {
		return fmt.Errorf("unsupported placeholder {s} (only {z}, {x} and {y} are allowed)")
	}
	return validateTileTemplate(s, false)
}

// validateMapStyleURL accepts an https:// URL with a host and no whitespace
// or semicolons (the origin goes into the Content-Security-Policy).
func validateMapStyleURL(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if strings.ContainsAny(s, " \t\r\n;") {
		return fmt.Errorf("must not contain whitespace or semicolons")
	}
	if !strings.HasPrefix(s, "https://") {
		return fmt.Errorf("must start with https://")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("must be a valid https:// URL with a host")
	}
	return nil
}

func validateTileTemplate(v any, allowEmpty bool) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("must be a string")
	}
	if allowEmpty && s == "" {
		return nil
	}
	if strings.ContainsAny(s, " \t\r\n;") {
		return fmt.Errorf("must not contain whitespace or semicolons")
	}
	if !strings.HasPrefix(s, "https://") {
		return fmt.Errorf("must start with https://")
	}
	// The authority of the template, up to the path, query or fragment.
	hostEnd := len(s)
	if i := strings.IndexAny(s[len("https://"):], "/?#"); i >= 0 {
		hostEnd = len("https://") + i
	}
	host := s[len("https://"):hostEnd]
	// The host may carry {s} (tile subdomain) and nothing else templated:
	// the CSP expands {s} to a fixed set of origins.
	if strings.ContainsAny(strings.ReplaceAll(host, "{s}", ""), "{}") {
		return fmt.Errorf("host may only contain the {s} placeholder")
	}
	// net/url rejects "{" in a host, so parse with {s} filled in.
	u, err := url.Parse(strings.ReplaceAll(s, "{s}", "a"))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return fmt.Errorf("must be a valid https:// URL with a host")
	}
	for _, ph := range []string{"{z}", "{x}", "{y}"} {
		if !strings.Contains(s, ph) {
			return fmt.Errorf("must contain %s placeholder", ph)
		}
	}
	// Reject any {...} placeholder other than {z}, {x}, {y} and a host {s}
	// ({r} and a path {s} have no CSP host to expand to).
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return fmt.Errorf("unclosed placeholder")
			}
			ph := s[i : i+end+1]
			switch {
			case ph == "{z}", ph == "{x}", ph == "{y}":
			case ph == "{s}" && i < hostEnd:
			default:
				return fmt.Errorf("unsupported placeholder %s (only {z}, {x}, {y} and {s} in the host are allowed)", ph)
			}
			i += end
		case '}':
			return fmt.Errorf("unmatched '}' in URL")
		}
	}
	return nil
}
