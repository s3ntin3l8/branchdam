package config

import (
	"strings"
	"testing"
)

func TestValidateInbox(t *testing.T) {
	const box = `
storageLocations:
  - name: box
    rootPath: /storage/inbox
    tier: TIER1_LOCAL_SCRATCH
    inbox: true
`
	for _, tc := range []struct {
		name, yaml, want string
	}{
		{"valid", box, ""},
		{"two", box + "  - {name: two, rootPath: /storage/two, tier: TIER1_LOCAL_SCRATCH, inbox: true}\n", "only one location"},
		{"read only", box + "    readOnly: true\n", "must be writable"},
		{"virtual", box + "    virtual: true\n", "must be writable"},
		{"wrong tier", strings.Replace(box, "TIER1_LOCAL_SCRATCH", "TIER2_EXPORTS", 1), "must have tier TIER1_LOCAL_SCRATCH"},
		{"tier 0", strings.Replace(box, "TIER1_LOCAL_SCRATCH", "TIER0_LOCAL_STAGING", 1), "must be writable"},
		{"inside a library", box + "  - {name: all, rootPath: /storage, tier: PROJECTS}\n", "must not overlap"},
		{"holds a library", box + "  - {name: sub, rootPath: /storage/inbox/x, tier: PROJECTS}\n", "must not overlap"},
		{"sibling with a shared prefix", box + "  - {name: s, rootPath: /storage/inbox2, tier: PROJECTS}\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.yaml))
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("Load: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("Load error = %v, want %q", err, tc.want)
			}
		})
	}
}
