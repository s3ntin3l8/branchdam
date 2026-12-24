package hashbackfill

import (
	"os"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
)

// TestMain reuses one migrated database; internal/db/template.go says why.
func TestMain(m *testing.M) {
	cleanup := db.EnableMigratedTemplate()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
