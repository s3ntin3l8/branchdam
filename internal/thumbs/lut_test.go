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
