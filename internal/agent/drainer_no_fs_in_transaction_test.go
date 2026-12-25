package agent_test

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/s3ntin3l8/branchdam/internal/agent"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

// TestDrainer_RebaseResolveDoesNotHoldTheWriter blocks the Tier-3 target
// resolve, as a stale NFS handle would, and requires another write to commit
// meanwhile.
func TestDrainer_RebaseResolveDoesNotHoldTheWriter(t *testing.T) {
	cases := []struct {
		eventType string
		payload   func(nodeUUID, target string) any
	}{
		{agent.EventPathRebased, func(nodeUUID, target string) any {
			return agent.PathRebasedPayload{NodeUUID: nodeUUID, TargetFilePath: target}
		}},
		{agent.EventNodeMoved, func(nodeUUID, target string) any {
			return agent.NodeMovedPayload{NodeUUID: nodeUUID, NewFilePath: target}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.eventType, func(t *testing.T) {
			env := setupTestDB(t)
			ctx := context.Background()

			entered := make(chan string, 1)
			release := make(chan struct{})
			drainer := agent.NewDrainer(env.db, env.guard, nil,
				agent.WithRebaseResolveHook(func(path string) {
					entered <- path
					<-release
				}))
			drainer.SetMaxRetries(1) // one pass gives the verdict

			nodeUUID := uuid.New().String()
			enqueueEvent(t, env.db, agent.EventNodeCreated, agent.NodeCreatedPayload{
				NodeUUID: nodeUUID, FilePath: filepath.Join(env.staging, "clip.mov"),
			})
			_, err := drainer.DrainAll(ctx)
			require.NoError(t, err)

			// Not copied into the archive yet, so the verdict is a refusal.
			target := filepath.Join(env.archive, "clip.mov")
			enqueueEvent(t, env.db, tc.eventType, tc.payload(nodeUUID, target))

			done := make(chan agent.DrainStats, 1)
			go func() {
				stats, err := drainer.ProcessPending(ctx, 10)
				if err != nil {
					t.Error(err)
				}
				done <- stats
			}()

			select {
			case got := <-entered:
				require.Equal(t, target, got)
			case <-time.After(testutil.Timeout(t, 10*time.Second)):
				t.Fatal("the rebase target was never resolved")
			}

			writeCtx, cancel := context.WithTimeout(ctx, testutil.Timeout(t, 5*time.Second))
			defer cancel()
			writeErr := env.db.InTx(writeCtx, func(q *sqlcgen.Queries) error {
				_, err := q.GetMediaNodeByUUID(writeCtx, nodeUUID)
				return err
			})
			close(release)
			require.NoError(t, writeErr, "the writer was held while the rebase target was being resolved")

			select {
			case stats := <-done:
				require.Equal(t, 1, stats.Failed)
			case <-time.After(testutil.Timeout(t, 10*time.Second)):
				t.Fatal("ProcessPending did not return")
			}
		})
	}
}

// TestNoFilesystemCallsInsideTheDrainerTransaction pins the shape the test
// above cannot: nothing reachable from applyEvent within this package may
// call the guard, resolve a path or touch os. Passing d.guard on to
// pipeline.TrashAssetTx / RestoreTrashedAssetTx is the documented exception
// (their moves are covered by the move log).
func TestNoFilesystemCallsInsideTheDrainerTransaction(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	files, err := filepath.Glob(filepath.Join(filepath.Dir(thisFile), "*.go"))
	require.NoError(t, err)

	funcs := map[string]*ast.FuncDecl{}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, f, nil, 0)
		require.NoError(t, err)
		for _, decl := range parsed.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				funcs[fn.Name.Name] = fn
			}
		}
	}
	require.Contains(t, funcs, "applyEvent", "the code shape changed")

	forbidden := map[string]bool{"resolveEventTarget": true, "rebaseResolver": true, "resolveRebase": true, "resolveRebaseTarget": true}
	seen := map[string]bool{}
	queue := []string{"applyEvent"}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		ast.Inspect(funcs[name].Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			var callee, recv string
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				callee = fun.Name
			case *ast.SelectorExpr:
				callee = fun.Sel.Name
				switch x := fun.X.(type) {
				case *ast.Ident:
					recv = x.Name
				case *ast.SelectorExpr:
					recv = x.Sel.Name
				}
			}
			if forbidden[callee] || recv == "guard" || recv == "os" || callee == "EvalSymlinks" {
				t.Errorf("%s: %s calls %s.%s inside the writer transaction", fset.Position(call.Pos()), name, recv, callee)
				return true
			}
			// Follow calls into this package: plain functions and methods on d.
			if _, local := funcs[callee]; local && (recv == "" || recv == "d") {
				queue = append(queue, callee)
			}
			return true
		})
	}
	require.True(t, seen["applyNodeMoved"] && seen["applyPathRebased"], "the apply functions were not reached")
}
