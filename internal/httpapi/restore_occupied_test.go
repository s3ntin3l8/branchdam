package httpapi

import (
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// A trashed asset whose original path holds another file again is a conflict:
// neither copy is touched.
func TestRestoreTrashed_OccupiedPathIsConflict(t *testing.T) {
	t.Parallel()
	env := newCompanionHTTPTestEnv(t)
	node := env.seedNode(t, "shots/a.jpg")
	rr := env.post(t, fmt.Sprintf("/api/v1/assets/%d/trash", node.ID), map[string]bool{"keepExports": true})
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.NoError(t, os.WriteFile(node.FilePath, []byte("new export"), 0o644))

	rr = env.post(t, fmt.Sprintf("/api/v1/assets/%d/restore", node.ID), nil)
	require.Equal(t, http.StatusConflict, rr.Code, rr.Body.String())

	got, err := os.ReadFile(node.FilePath)
	require.NoError(t, err)
	require.Equal(t, "new export", string(got))
	require.FileExists(t, env.trashCopyPath(node))
	row, err := env.db.Reader.GetMediaNodeByID(t.Context(), node.ID)
	require.NoError(t, err)
	require.Equal(t, "TRASHED", row.LifecycleState)
}
