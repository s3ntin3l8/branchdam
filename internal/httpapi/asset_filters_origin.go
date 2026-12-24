package httpapi

import "database/sql"

// originKinds are node_origins.kind's values (migration 00121).
var originKinds = []string{"mobile", "agent", "browser", "scan", "inbox"}

// originFilterParams validates the origin and device filters and encodes
// each as the JSON array the list queries read.
func originFilterParams(in *ListAssetsInput) (origin, device sql.NullString, err error) {
	kinds, err := normalizeStringFilterList("origin", in.Origin, 16, originKinds)
	if err != nil {
		return origin, device, err
	}
	devices, err := normalizeStringFilterList("device", in.Device, 128, nil)
	if err != nil {
		return origin, device, err
	}
	if origin, err = encodeStringFilterJSON(kinds); err != nil {
		return origin, device, err
	}
	device, err = encodeStringFilterJSON(devices)
	return origin, device, err
}
