package httpapi

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTUSErrorCodes_Documented: every ERR_* literal in the tus sources has a
// row in the tus error-code table of docs/agent-api.md, which the companion
// clients classify failures by.
func TestTUSErrorCodes_Documented(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/agent-api.md")
	require.NoError(t, err)
	_, section, found := strings.Cut(string(doc), "\n### Resumable (tus) upload error codes\n")
	require.True(t, found, "docs/agent-api.md has no tus error-code section")
	section, _, _ = strings.Cut(section, "\nServer-side paths a device sends")

	documented := map[string]bool{}
	codeInCell := regexp.MustCompile("`(ERR_[A-Z_]+)`")
	for _, line := range strings.Split(section, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		for _, m := range codeInCell.FindAllStringSubmatch(cells[1], -1) {
			documented[m[1]] = true
		}
	}

	files, err := filepath.Glob("../tusupload/*.go")
	require.NoError(t, err)
	require.NotEmpty(t, files)
	literal := regexp.MustCompile(`"(ERR_[A-Z_]*)"`)
	for _, file := range append(files, "tus_upload.go") {
		src, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, m := range literal.FindAllStringSubmatch(string(src), -1) {
			assert.True(t, documented[m[1]], "%s: %s has no row in the tus error-code table of docs/agent-api.md", file, m[1])
		}
	}
}
