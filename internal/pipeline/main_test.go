package pipeline

import (
	"os"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db"
)

// Most tests open a fresh database; copying one migrated file is far cheaper
// than replaying every migration (about 0.3 s each under -race).
func TestMain(m *testing.M) {
	cleanup := db.EnableMigratedTemplate()
	code := m.Run()
	cleanup()
	os.Exit(code)
}
