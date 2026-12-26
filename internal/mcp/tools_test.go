package mcp

import (
	"context"
	"reflect"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The input list in search_assets' description is written by hand.
func TestSearchAssetsDescriptionNamesEveryFilter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "t", Version: "t"}, nil)
	registerTools(server, nil, "")
	serverSide, clientSide := sdkmcp.NewInMemoryTransports()
	_, err := server.Connect(ctx, serverSide, nil)
	require.NoError(t, err)
	session, err := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "t", Version: "t"}, nil).Connect(ctx, clientSide, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	res, err := session.ListTools(ctx, nil)
	require.NoError(t, err)

	var description string
	for _, tool := range res.Tools {
		if tool.Name == "search_assets" {
			description = tool.Description
		}
	}
	_, list, found := strings.Cut(description, "Inputs match the asset list: ")
	require.True(t, found)
	list, _, found = strings.Cut(list, ". ")
	require.True(t, found)
	named := strings.Split(list, ", ")

	for _, field := range reflect.VisibleFields(reflect.TypeFor[AssetFilterInput]()) {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		assert.Contains(t, named, name)
	}
}
