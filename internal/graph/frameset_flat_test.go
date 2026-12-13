package graph

import (
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/naming"
)

func TestSplitFlatChain(t *testing.T) {
	// {frame number, capture second}
	cases := []struct {
		name  string
		shots [][2]int
		want  []int
	}{
		{"empty", nil, nil},
		{"one run", [][2]int{{1, 0}, {2, 2}, {3, 4}}, []int{3}},
		{"numbering restarts", [][2]int{{1, 0}, {2, 2}, {3, 4}, {1, 6}, {2, 8}}, []int{3, 2}},
		{"pause over five medians", [][2]int{{1, 0}, {2, 2}, {3, 4}, {4, 15}}, []int{3, 1}},
		{"pause of five medians", [][2]int{{1, 0}, {2, 2}, {3, 4}, {4, 14}}, []int{4}},
		{"ten minute limit", [][2]int{{1, 0}, {2, 700}, {3, 1400}}, []int{1, 1, 1}},
		{"DNG and JPG pairs", [][2]int{{1, 0}, {1, 0}, {2, 2}, {2, 2}, {3, 4}, {3, 4}}, []int{6}},
		{"aborted start", [][2]int{{1, 0}, {1, 9}, {2, 11}, {3, 13}}, []int{1, 3}},
		{"all within one second", [][2]int{{1, 0}, {2, 0}, {3, 0}}, []int{3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var chain []flatFrame
			for i, s := range tc.shots {
				chain = append(chain, flatFrame{
					frame:    frame{node: sqlcgen.ListFrameDirNodesRow{ID: int64(i)}, info: naming.FrameInfo{Number: s[0]}},
					captured: int64(s[1]),
				})
			}
			var got []int
			for _, set := range splitFlatChain(chain) {
				got = append(got, len(set))
			}
			if len(got) != len(tc.want) {
				t.Fatalf("set sizes = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("set sizes = %v, want %v", got, tc.want)
				}
			}
		})
	}
}
