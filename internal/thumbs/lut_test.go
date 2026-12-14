package thumbs

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/s3ntin3l8/branchdam/internal/probe"
	"github.com/s3ntin3l8/branchdam/internal/storage"
)

func makeIdentityCube(size int) []byte {
	var buf bytes.Buffer
	buf.WriteString("# test identity LUT\n")
	buf.WriteString("TITLE \"Test\"\n")
	buf.WriteString("LUT_3D_SIZE ")
	buf.WriteString(string(rune('0' + size)))
	buf.WriteByte('\n')
	for range size * size * size {
		buf.WriteString("0.5 0.5 0.5\n")
	}
	return buf.Bytes()
}

func TestValidateCubeLUT(t *testing.T) {
	t.Run("valid 2x2x2 cube", func(t *testing.T) {
		if err := ValidateCubeLUT(makeIdentityCube(2)); err != nil {
			t.Fatalf("ValidateCubeLUT: %v", err)
		}
	})

	t.Run("empty", func(t *testing.T) {
		if err := ValidateCubeLUT(nil); !errors.Is(err, ErrInvalidLUT) {
			t.Errorf("err = %v, want ErrInvalidLUT", err)
		}
	})

	t.Run("oversized", func(t *testing.T) {
		data := make([]byte, MaxLUTBytes+1)
		if err := ValidateCubeLUT(data); !errors.Is(err, ErrInvalidLUT) {
			t.Errorf("err = %v, want ErrInvalidLUT", err)
		}
	})

	t.Run("binary / NUL byte", func(t *testing.T) {
		if err := ValidateCubeLUT([]byte("LUT_3D_SIZE 2\n\x00")); !errors.Is(err, ErrInvalidLUT) {
			t.Errorf("err = %v, want ErrInvalidLUT", err)
		}
	})

	t.Run("size out of range", func(t *testing.T) {
		for _, bad := range []string{"LUT_3D_SIZE 1\n0 0 0\n", "LUT_3D_SIZE 66\n"} {
			if err := ValidateCubeLUT([]byte(bad)); !errors.Is(err, ErrInvalidLUT) {
				t.Errorf("for %q: err = %v, want ErrInvalidLUT", bad, err)
			}
		}
	})

	t.Run("wrong row count", func(t *testing.T) {
		bad := "LUT_3D_SIZE 2\n0 0 0\n1 1 1\n"
		if err := ValidateCubeLUT([]byte(bad)); !errors.Is(err, ErrInvalidLUT) {
			t.Errorf("err = %v, want ErrInvalidLUT", err)
		}
	})

	t.Run("value out of range", func(t *testing.T) {
		bad := "LUT_3D_SIZE 2\n0 0 0\n0 0 0\n0 0 0\n0 0 0\n0 0 0\n0 0 0\n0 0 0\n1.5 0 0\n"
		if err := ValidateCubeLUT([]byte(bad)); !errors.Is(err, ErrInvalidLUT) {
			t.Errorf("err = %v, want ErrInvalidLUT", err)
		}
	})

	t.Run("UTF-8 BOM and LUT_3D_INPUT_RANGE", func(t *testing.T) {
		cube := append([]byte("\xef\xbb\xbfLUT_3D_INPUT_RANGE 0.0 1.0\n"), makeIdentityCube(2)...)
		if err := ValidateCubeLUT(cube); err != nil {
			t.Fatalf("ValidateCubeLUT with BOM and LUT_3D_INPUT_RANGE: %v", err)
		}
	})

	t.Run("invalid LUT_3D_INPUT_RANGE", func(t *testing.T) {
		for _, header := range []string{
			"LUT_3D_INPUT_RANGE 0.0\n",
			"LUT_3D_INPUT_RANGE 1.0 0.0\n",
			"LUT_3D_INPUT_RANGE 0.0 nan\n",
		} {
			cube := append([]byte(header), makeIdentityCube(2)...)
			if err := ValidateCubeLUT(cube); !errors.Is(err, ErrInvalidLUT) {
				t.Errorf("for %q: err = %v, want ErrInvalidLUT", header, err)
			}
		}
	})
}

func TestCacheLUTLifecycle(t *testing.T) {
	c := New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	lutDir := filepath.Join(t.TempDir(), "luts")
	c.SetLUTDir(lutDir)

	if got := c.lutPath(probe.ColorProfileDLogM); got != "" {
		t.Fatalf("expected no LUT initially, got %q", got)
	}

	data := makeIdentityCube(2)
	st, replaced, err := c.SaveLUT(probe.ColorProfileDLogM, data)
	if err != nil {
		t.Fatalf("SaveLUT: %v", err)
	}
	if replaced {
		t.Error("expected replaced=false on first save")
	}
	if !st.Configured || st.FileName != "dlog_m.cube" || st.SizeBytes != int64(len(data)) {
		t.Errorf("unexpected status: %+v", st)
	}
	if got := c.lutPath(probe.ColorProfileDLogM); got != filepath.Join(lutDir, "dlog_m.cube") {
		t.Errorf("lutPath = %q", got)
	}

	// Replace
	_, replaced, err = c.SaveLUT(probe.ColorProfileDLogM, data)
	if err != nil {
		t.Fatalf("SaveLUT replace: %v", err)
	}
	if !replaced {
		t.Error("expected replaced=true on second save")
	}

	// Remove
	removed, err := c.RemoveLUT(probe.ColorProfileDLogM)
	if err != nil || !removed {
		t.Fatalf("RemoveLUT: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(lutDir, "dlog_m.cube")); !os.IsNotExist(err) {
		t.Errorf("expected file removed, stat err = %v", err)
	}
	if got := c.lutPath(probe.ColorProfileDLogM); got != "" {
		t.Errorf("expected empty lutPath after remove, got %q", got)
	}
}

func TestCacheLUTStageRollback(t *testing.T) {
	c := New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	lutDir := filepath.Join(t.TempDir(), "luts")
	c.SetLUTDir(lutDir)

	first := makeIdentityCube(2)
	second := append([]byte("# replacement\n"), makeIdentityCube(2)...)

	// Rollback of fresh save removes the file.
	staged, err := c.StageSaveLUT(probe.ColorProfileDLogM, first)
	if err != nil {
		t.Fatalf("StageSaveLUT fresh: %v", err)
	}
	staged.Rollback()
	if got := c.lutPath(probe.ColorProfileDLogM); got != "" {
		t.Fatalf("expected no LUT after fresh rollback, got %q", got)
	}

	// Commit fresh save, then stage replace and rollback -> original bytes remain.
	if _, _, err := c.SaveLUT(probe.ColorProfileDLogM, first); err != nil {
		t.Fatalf("SaveLUT: %v", err)
	}
	stagedReplace, err := c.StageSaveLUT(probe.ColorProfileDLogM, second)
	if err != nil {
		t.Fatalf("StageSaveLUT replace: %v", err)
	}
	if !stagedReplace.Replaced {
		t.Error("expected Replaced=true")
	}
	stagedReplace.Rollback()
	gotBytes, err := os.ReadFile(filepath.Join(lutDir, "dlog_m.cube"))
	if err != nil || !bytes.Equal(gotBytes, first) {
		t.Fatalf("expected original LUT restored on replace rollback, err=%v", err)
	}

	// Stage remove and rollback -> original bytes remain.
	stagedRemove, removed, err := c.StageRemoveLUT(probe.ColorProfileDLogM)
	if err != nil || !removed {
		t.Fatalf("StageRemoveLUT: removed=%v err=%v", removed, err)
	}
	stagedRemove.Rollback()
	gotBytes, err = os.ReadFile(filepath.Join(lutDir, "dlog_m.cube"))
	if err != nil || !bytes.Equal(gotBytes, first) {
		t.Fatalf("expected original LUT restored on remove rollback, err=%v", err)
	}
}
