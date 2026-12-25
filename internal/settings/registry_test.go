package settings

import (
	"strings"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/config"
)

// TestFieldsWellFormed pins the registry's own internal contract: every
// entry has a unique Key, a working Get/Set round-trip against a
// representative value for its Kind, and a non-editable field always
// carries a ReadOnlyReason (otherwise the settings API would have nothing
// to show the operator for why the field is greyed out).
func TestFieldsWellFormed(t *testing.T) {
	seen := make(map[string]bool)
	for _, f := range Fields() {
		if f.Key == "" {
			t.Fatal("field with empty Key")
		}
		if seen[f.Key] {
			t.Errorf("duplicate field key %q", f.Key)
		}
		seen[f.Key] = true

		if !f.Editable && f.ReadOnlyReason == "" {
			t.Errorf("field %q is not editable but has no ReadOnlyReason", f.Key)
		}
		if f.Editable && f.Apply == ApplyNever {
			t.Errorf("field %q is editable but ApplyNever -- an editable field must be Live or Restart", f.Key)
		}

		var sample any
		switch f.Type {
		case KindString:
			sample = "x"
		case KindInt:
			sample = 1
		case KindBool:
			sample = true
		case KindStringList:
			sample = []string{"x"}
		case KindPathRewriteList:
			sample = []config.PathRewrite{{From: "x", To: "y"}}
		case KindCameraClockOffsetList:
			sample = []config.CameraClockOffset{{Camera: "X100V", OffsetSeconds: 3600}}
		case KindCameraTimezoneList:
			sample = []config.CameraTimezone{{Camera: "EOS 600D", Timezone: "Europe/Berlin"}}
		case KindCameraNameList:
			sample = []config.CameraName{{Camera: "PP-101", Name: "Osmo Pocket 3"}}
		default:
			t.Fatalf("field %q has unhandled Kind %v", f.Key, f.Type)
		}

		cfg := &config.Config{}
		if err := f.Set(cfg, sample); err != nil {
			t.Errorf("field %q: Set(%v) = %v, want nil", f.Key, sample, err)
			continue
		}
		got := f.Get(cfg)
		if !equalAny(got, sample) {
			t.Errorf("field %q: Get() after Set(%v) = %v, want the same value round-tripped", f.Key, sample, got)
		}
	}
}

func equalAny(a, b any) bool {
	as, aok := a.([]string)
	bs, bok := b.([]string)
	if aok || bok {
		if !aok || !bok || len(as) != len(bs) {
			return false
		}
		for i := range as {
			if as[i] != bs[i] {
				return false
			}
		}
		return true
	}
	ar, arok := a.([]config.PathRewrite)
	br, brok := b.([]config.PathRewrite)
	if arok || brok {
		if !arok || !brok || len(ar) != len(br) {
			return false
		}
		for i := range ar {
			if ar[i] != br[i] {
				return false
			}
		}
		return true
	}
	ac, acok := a.([]config.CameraClockOffset)
	bc, bcok := b.([]config.CameraClockOffset)
	if acok || bcok {
		if !acok || !bcok || len(ac) != len(bc) {
			return false
		}
		for i := range ac {
			if ac[i] != bc[i] {
				return false
			}
		}
		return true
	}
	at, atok := a.([]config.CameraTimezone)
	bt, btok := b.([]config.CameraTimezone)
	if atok || btok {
		if !atok || !btok || len(at) != len(bt) {
			return false
		}
		for i := range at {
			if at[i] != bt[i] {
				return false
			}
		}
		return true
	}
	an, anok := a.([]config.CameraName)
	bn, bnok := b.([]config.CameraName)
	if anok || bnok {
		if !anok || !bnok || len(an) != len(bn) {
			return false
		}
		for i := range an {
			if an[i] != bn[i] {
				return false
			}
		}
		return true
	}
	return a == b
}

func TestLookupFindsEveryRegisteredField(t *testing.T) {
	for _, f := range Fields() {
		got, ok := Lookup(f.Key)
		if !ok {
			t.Errorf("Lookup(%q) not found", f.Key)
			continue
		}
		if got.Key != f.Key {
			t.Errorf("Lookup(%q).Key = %q", f.Key, got.Key)
		}
	}
	if _, ok := Lookup("not.a.real.field"); ok {
		t.Error("Lookup(unregistered) = ok, want not found")
	}
}

func TestKindAndApplyModeString(t *testing.T) {
	kinds := []struct {
		k    Kind
		want string
	}{
		{KindString, "string"},
		{KindInt, "int"},
		{KindBool, "bool"},
		{KindStringList, "stringList"},
		{KindPathRewriteList, "pathRewriteList"},
		{KindCameraClockOffsetList, "cameraClockOffsetList"},
		{Kind(999), "unknown"},
	}
	for _, tc := range kinds {
		if got := tc.k.String(); got != tc.want {
			t.Errorf("Kind(%d).String() = %q, want %q", tc.k, got, tc.want)
		}
	}

	modes := []struct {
		m    ApplyMode
		want string
	}{
		{ApplyLive, "live"},
		{ApplyRestart, "restart"},
		{ApplyNever, "never"},
		{ApplyMode(999), "unknown"},
	}
	for _, tc := range modes {
		if got := tc.m.String(); got != tc.want {
			t.Errorf("ApplyMode(%d).String() = %q, want %q", tc.m, got, tc.want)
		}
	}
}

func TestTrustedProxiesFieldValidation(t *testing.T) {
	field, ok := Lookup("http.trustedProxies")
	if !ok {
		t.Fatal("http.trustedProxies not registered")
	}

	valid := [][]string{
		nil,
		{},
		{"*"},
		{"10.0.0.1"},
		{"10.0.0.0/24"},
		{"2001:db8::1"},
		{"2001:db8::/32"},
		{" 10.0.0.1 "},
	}
	for _, entries := range valid {
		if err := field.Validate(entries); err != nil {
			t.Errorf("Validate(%v) = %v, want nil", entries, err)
		}
	}

	invalid := []struct {
		name    string
		value   any
		wantErr string
	}{
		{"wrong type", "10.0.0.1", "must be a string list"},
		{"empty entry", []string{""}, "proxy entry cannot be empty"},
		{"invalid IP", []string{"not-an-ip"}, "invalid IP address"},
		{"invalid CIDR", []string{"10.0.0.0/not-a-prefix"}, "invalid CIDR"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := field.Validate(tc.value)
			if err == nil {
				t.Fatal("Validate = nil, want error")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("Validate error = %q, want it to contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestTrustedProxiesFieldSetRejectsWrongType(t *testing.T) {
	field, ok := Lookup("http.trustedProxies")
	if !ok {
		t.Fatal("http.trustedProxies not registered")
	}

	cfg := &config.Config{}
	if err := field.Set(cfg, "10.0.0.1"); err == nil {
		t.Fatal("Set with wrong type = nil, want error")
	}
}

// TestTranscribeModelValidation pins the field's own default and the
// Hugging Face ids an OpenAI-compatible engine serves: unlike faces.model,
// a slash is normal and must be accepted, or the documented default could
// not be saved through the settings API.
func TestTranscribeModelValidation(t *testing.T) {
	field, ok := Lookup("transcribe.model")
	if !ok {
		t.Fatal("transcribe.model not registered")
	}
	for _, good := range []string{
		"Systran/faster-whisper-large-v3-turbo",
		"Systran/faster-whisper-small",
		"whisper-1",
	} {
		if err := field.Validate(good); err != nil {
			t.Errorf("model %q: %v", good, err)
		}
	}
	for _, bad := range []string{"", " Systran/faster-whisper-small", "Systran/faster whisper", `Systran\whisper`} {
		if err := field.Validate(bad); err == nil {
			t.Errorf("model %q accepted", bad)
		}
	}
}

func TestImmichLibraryPathPrefixValidation(t *testing.T) {
	for _, field := range Fields() {
		if field.Key != "immich.libraryPathPrefix" {
			continue
		}
		for _, prefix := range []string{"", "/photos/exports"} {
			if err := field.Validate(prefix); err != nil {
				t.Errorf("valid prefix %q: %v", prefix, err)
			}
		}
		if err := field.Validate("photos/exports"); err == nil {
			t.Error("relative library prefix accepted")
		}
		return
	}
	t.Fatal("library path prefix setting missing")
}

// TestOcrFieldsEditableAndLive pins the OCR group's contract: every field
// is settable from the Settings UI and takes effect on the next worker pass
// with no config.yaml edit or restart.
func TestOcrFieldsEditableAndLive(t *testing.T) {
	required := map[string]bool{
		"ocr.enabled": false, "ocr.url": false, "ocr.minConfidence": false, "ocr.maxFramesPerClip": false,
	}
	for _, field := range Fields() {
		if !strings.HasPrefix(field.Key, "ocr.") {
			continue
		}
		if _, ok := required[field.Key]; ok {
			required[field.Key] = true
		}
		if !field.Editable {
			t.Errorf("%s is not editable", field.Key)
		}
		if field.Apply != ApplyLive {
			t.Errorf("%s apply = %s, want live", field.Key, field.Apply)
		}
		if field.Group != "OCR" {
			t.Errorf("%s group = %q, want OCR", field.Key, field.Group)
		}
	}
	for key, seen := range required {
		if !seen {
			t.Errorf("%s is not registered", key)
		}
	}
}

func TestOcrURLAndRangesValidation(t *testing.T) {
	urlField, ok := Lookup("ocr.url")
	if !ok {
		t.Fatal("ocr.url not registered")
	}
	for _, good := range []string{"", "http://branchdam-ocr:8080", "https://ocr.internal:443"} {
		if err := urlField.Validate(good); err != nil {
			t.Errorf("url %q: %v", good, err)
		}
	}
	for _, bad := range []string{"branchdam-ocr:8080", "ftp://ocr", "http://"} {
		if err := urlField.Validate(bad); err == nil {
			t.Errorf("url %q accepted", bad)
		}
	}
	conf, _ := Lookup("ocr.minConfidence")
	for _, bad := range []any{0, 100, "60"} {
		if err := conf.Validate(bad); err == nil {
			t.Errorf("minConfidence %v accepted", bad)
		}
	}
	frames, _ := Lookup("ocr.maxFramesPerClip")
	for _, bad := range []any{0, 201, "20"} {
		if err := frames.Validate(bad); err == nil {
			t.Errorf("maxFramesPerClip %v accepted", bad)
		}
	}
}

func TestValidateFacesMaxFramesPerClip(t *testing.T) {
	frames, ok := Lookup("faces.maxFramesPerClip")
	if !ok {
		t.Fatal("faces.maxFramesPerClip is not registered")
	}
	for _, bad := range []any{0, 201, "20"} {
		if err := frames.Validate(bad); err == nil {
			t.Errorf("maxFramesPerClip %v accepted", bad)
		}
	}
	for _, good := range []any{1, 200} {
		if err := frames.Validate(good); err != nil {
			t.Errorf("maxFramesPerClip %v: %v", good, err)
		}
	}
}

func TestValidateMapTileURL(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		dark      bool // validate as map.tileUrlDark
		ok        bool
	}{
		{"plain", "https://tile.openstreetmap.org/{z}/{x}/{y}.png", false, true},
		{"subdomain host", "https://{s}.basemaps.cartocdn.com/light_all/{z}/{x}/{y}.png", false, true},
		{"subdomain in host label", "https://tiles-{s}.example.com:8443/{z}/{x}/{y}.png", false, true},
		{"subdomain in path", "https://tile.example.com/{s}/{z}/{x}/{y}.png", false, false},
		{"retina placeholder", "https://tile.example.com/{z}/{x}/{y}{r}.png", false, false},
		{"other host placeholder", "https://{z}.example.com/{z}/{x}/{y}.png", false, false},
		{"http", "http://{s}.example.com/{z}/{x}/{y}.png", false, false},
		{"missing y", "https://{s}.example.com/{z}/{x}.png", false, false},
		{"empty tile url", "", false, false},
		{"empty dark url", "", true, true},
		{"dark subdomain", "https://{s}.basemaps.cartocdn.com/dark_all/{z}/{x}/{y}.png", true, true},
		{"bad dark", "http://x.example.com/{z}/{x}/{y}.png", true, false},
	} {
		validate := validateMapTileURL
		if tc.dark {
			validate = validateMapTileURLDark
		}
		if err := validate(tc.url); (err == nil) != tc.ok {
			t.Errorf("%s: validate(%q) = %v, want ok=%v", tc.name, tc.url, err, tc.ok)
		}
	}
}

func TestValidateMapRendererAndStyleURL(t *testing.T) {
	var renderer, style Field
	for _, f := range mapFields {
		switch f.Key {
		case "map.renderer":
			renderer = f
		case "map.styleUrl":
			style = f
		}
	}
	for _, v := range []string{"raster", "vector", "mapbox"} {
		if err := renderer.Validate(v); err != nil {
			t.Errorf("map.renderer %q rejected: %v", v, err)
		}
	}
	for _, v := range []any{"foo", "", "Vector", 1} {
		if err := renderer.Validate(v); err == nil {
			t.Errorf("map.renderer %v accepted", v)
		}
	}
	for _, v := range []string{"https://tiles.openfreemap.org/styles/liberty", "https://maps.example.com:8443/style.json"} {
		if err := style.Validate(v); err != nil {
			t.Errorf("map.styleUrl %q rejected: %v", v, err)
		}
	}
	for _, v := range []any{"http://tiles.openfreemap.org/styles/liberty", "", "https://", "https:///style.json", "https://a.com/x;y", "https://a.com/ x", 3} {
		if err := style.Validate(v); err == nil {
			t.Errorf("map.styleUrl %v accepted", v)
		}
	}
}

func TestValidateMapTerrainURL(t *testing.T) {
	var terrain Field
	for _, f := range mapFields {
		if f.Key == "map.terrainUrl" {
			terrain = f
		}
	}
	for _, v := range []string{
		"",
		"https://s3.amazonaws.com/elevation-tiles-prod/terrarium/{z}/{x}/{y}.png",
		"https://dem.example.com:8443/{z}/{x}/{y}.png?key=abc",
	} {
		if err := terrain.Validate(v); err != nil {
			t.Errorf("map.terrainUrl %q rejected: %v", v, err)
		}
	}
	for _, v := range []any{
		"http://s3.amazonaws.com/terrarium/{z}/{x}/{y}.png",
		"https://s3.amazonaws.com/terrarium/{z}/{x}.png",
		"https://{s}.example.com/{z}/{x}/{y}.png",
		"https://example.com/{z}/{x}/{y}/{r}.png",
		"https://example.com/{z}/{x}/{y}.png;x",
		"https://example.com/ {z}/{x}/{y}.png",
		3,
	} {
		if err := terrain.Validate(v); err == nil {
			t.Errorf("map.terrainUrl %v accepted", v)
		}
	}
}

func mapField(t *testing.T, key string) Field {
	t.Helper()
	for _, f := range mapFields {
		if f.Key == key {
			return f
		}
	}
	t.Fatalf("no field %s", key)
	return Field{}
}

func TestValidateMapboxToken(t *testing.T) {
	f := mapField(t, "map.mapboxToken")
	if f.Secret {
		t.Error("map.mapboxToken must not be Secret: a public token reaches every browser")
	}
	for _, v := range []string{"", "pk.abc", "pk.eyJ1IjoiYSIsImEiOiJiIn0.x-y_z"} {
		if err := f.Validate(v); err != nil {
			t.Errorf("token %q rejected: %v", v, err)
		}
	}
	for _, v := range []any{"sk.abc", "pk.a b", "pk.", "abc", " pk.abc", "pk.abc\n", 1} {
		if err := f.Validate(v); err == nil {
			t.Errorf("token %v accepted", v)
		}
	}
	if err := f.Validate("sk.abc"); err == nil || !strings.Contains(err.Error(), "Use a public token") {
		t.Errorf("sk. token error = %v, want the public-token hint", err)
	}
}

func TestValidateMapboxStyleURL(t *testing.T) {
	f := mapField(t, "map.mapboxStyleUrl")
	for _, v := range []string{"mapbox://styles/mapbox/light-v11", "mapbox://styles/mapbox/standard", "mapbox://styles/me/cl_x9"} {
		if err := f.Validate(v); err != nil {
			t.Errorf("style %q rejected: %v", v, err)
		}
	}
	for _, v := range []any{"https://api.mapbox.com/styles/v1/mapbox/light-v11", "", "mapbox://styles/mapbox", "mapbox://styles/a/b/c", "mapbox://styles/a/b c", 2} {
		if err := f.Validate(v); err == nil {
			t.Errorf("style %v accepted", v)
		}
	}
}

func TestValidateTranscribeLanguages(t *testing.T) {
	f, ok := Lookup("transcribe.languages")
	if !ok {
		t.Fatal("transcribe.languages not registered")
	}
	if f.Type != KindStringList || f.Apply != ApplyLive || f.Group != "Transcription" || f.Label != "Allowed Languages" || !f.Editable {
		t.Fatalf("unexpected field metadata: %+v", f)
	}
	if !strings.Contains(f.Doc, "Language Hint") {
		t.Errorf("Doc should note that a fixed Language Hint makes the list have no effect: %q", f.Doc)
	}
	for _, valid := range [][]string{nil, {}, {"de", "en"}, {"DE", "En"}} {
		if err := f.Validate(valid); err != nil {
			t.Errorf("Validate(%v) = %v, want nil", valid, err)
		}
	}
	invalid := []struct {
		in   any
		want string
	}{
		{[]string{"auto"}, "auto"},
		{[]string{"AUTO"}, "auto"},
		{[]string{"german"}, "ISO 639-1"},
		{[]string{"de", ""}, "empty"},
		{[]string{"en-us"}, "ISO 639-1"},
		{"de", "string list"},
	}
	for _, tc := range invalid {
		err := f.Validate(tc.in)
		if err == nil {
			t.Errorf("Validate(%v) = nil, want error containing %q", tc.in, tc.want)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Validate(%v) = %q, want substring %q", tc.in, err.Error(), tc.want)
		}
	}

	cfg := &config.Config{}
	in := []string{"DE", "en", "de", " EN "}
	if err := f.Set(cfg, in); err != nil {
		t.Fatalf("Set: %v", err)
	}
	got := f.Get(cfg).([]string)
	if len(got) != 2 || got[0] != "de" || got[1] != "en" {
		t.Fatalf("Get after Set(%v) = %v, want [de en]", in, got)
	}
	if in[0] != "DE" {
		t.Errorf("Set mutated input slice: %v", in)
	}
}
