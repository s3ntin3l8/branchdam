package thumbs

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

		postSize := strings.Replace(string(makeIdentityCube(2)), "LUT_3D_SIZE 2\n", "LUT_3D_SIZE 2\nLUT_3D_INPUT_RANGE 0.0 1.0\n", 1)
		withBOMAndPostSize := append([]byte("\xef\xbb\xbf"), postSize...)
		if err := ValidateCubeLUT(withBOMAndPostSize); err != nil {
			t.Fatalf("ValidateCubeLUT with BOM and post-size LUT_3D_INPUT_RANGE: %v", err)
		}
		norm := normalizeCubeLUT(withBOMAndPostSize)
		if err := ValidateCubeLUT(norm); err != nil {
			t.Fatalf("ValidateCubeLUT on normalized cube: %v", err)
		}
		if bytes.HasPrefix(norm, []byte{0xEF, 0xBB, 0xBF}) {
			t.Errorf("normalized cube still has UTF-8 BOM")
		}
		normStr := string(norm)
		rangeIdx := strings.Index(normStr, "LUT_3D_INPUT_RANGE")
		sizeIdx := strings.Index(normStr, "LUT_3D_SIZE")
		if rangeIdx < 0 || sizeIdx < 0 || rangeIdx > sizeIdx {
			t.Errorf("expected LUT_3D_INPUT_RANGE before LUT_3D_SIZE in normalized cube, got:\n%s", normStr)
		}
	})

	t.Run("indented directives trimmed for ffmpeg", func(t *testing.T) {
		indented := "  TITLE \"Indented\"\n  DOMAIN_MIN 0 0 0\n  DOMAIN_MAX 1 1 1\n  LUT_3D_SIZE 2\n  LUT_3D_INPUT_RANGE 0.0 1.0\n" +
			strings.Repeat("0.5 0.5 0.5\n", 8)
		if err := ValidateCubeLUT([]byte(indented)); err != nil {
			t.Fatalf("ValidateCubeLUT indented: %v", err)
		}
		norm := string(normalizeCubeLUT([]byte(indented)))
		for _, kw := range []string{"TITLE", "DOMAIN_MIN", "DOMAIN_MAX", "LUT_3D_SIZE", "LUT_3D_INPUT_RANGE"} {
			if !strings.Contains(norm, "\n"+kw+" ") && !strings.HasPrefix(norm, kw+" ") {
				t.Errorf("expected %s at start of line in normalized cube, got:\n%s", kw, norm)
			}
		}
		// Also test indented directives without post-size LUT_3D_INPUT_RANGE.
		indentedNoRange := "  LUT_3D_SIZE 2\n" + strings.Repeat("0.5 0.5 0.5\n", 8)
		normNoRange := string(normalizeCubeLUT([]byte(indentedNoRange)))
		if !strings.HasPrefix(normNoRange, "LUT_3D_SIZE 2\n") {
			t.Errorf("expected trimmed LUT_3D_SIZE without post-size range, got:\n%s", normNoRange)
		}
		if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
			cubePath := filepath.Join(t.TempDir(), "indented.cube")
			if err := os.WriteFile(cubePath, []byte(norm), 0o600); err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
			outImg := filepath.Join(t.TempDir(), "out.jpg")
			cmd := exec.Command(ffmpegPath, "-y", "-f", "lavfi", "-i", "color=c=gray:s=16x16:d=0.1", "-vf", "lut3d=file="+cubePath, "-frames:v", "1", outImg)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("ffmpeg lut3d failed on normalized indented cube: %v\n%s", err, out)
			}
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

	if got := c.lutPath(probe.ColorProfileDLogM, ""); got != "" {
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
	if got := c.lutPath(probe.ColorProfileDLogM, ""); got != filepath.Join(lutDir, "dlog_m.cube") {
		t.Errorf("lutPath = %q", got)
	}

	// Replace with BOM + post-size LUT_3D_INPUT_RANGE and verify stored bytes are normalized and ffmpeg-loadable.
	bomPostRange := append([]byte("\xef\xbb\xbf"), strings.Replace(string(data), "LUT_3D_SIZE 2\n", "LUT_3D_SIZE 2\nLUT_3D_INPUT_RANGE 0.0 1.0\n", 1)...)
	st, replaced, err = c.SaveLUT(probe.ColorProfileDLogM, bomPostRange)
	if err != nil {
		t.Fatalf("SaveLUT replace with BOM/post-size range: %v", err)
	}
	if !replaced {
		t.Error("expected replaced=true on second save")
	}
	stored, err := os.ReadFile(filepath.Join(lutDir, "dlog_m.cube"))
	if err != nil {
		t.Fatalf("ReadFile stored LUT: %v", err)
	}
	if bytes.HasPrefix(stored, []byte{0xEF, 0xBB, 0xBF}) {
		t.Errorf("stored LUT still has UTF-8 BOM")
	}
	if idxR, idxS := bytes.Index(stored, []byte("LUT_3D_INPUT_RANGE")), bytes.Index(stored, []byte("LUT_3D_SIZE")); idxR < 0 || idxS < 0 || idxR > idxS {
		t.Errorf("expected LUT_3D_INPUT_RANGE before LUT_3D_SIZE in stored LUT, got:\n%s", stored)
	}
	if st.SizeBytes != int64(len(stored)) {
		t.Errorf("SizeBytes = %d, want %d", st.SizeBytes, len(stored))
	}
	if ffmpegPath, err := exec.LookPath("ffmpeg"); err == nil {
		outImg := filepath.Join(t.TempDir(), "lut-out.jpg")
		cmd := exec.Command(ffmpegPath, "-y", "-f", "lavfi", "-i", "color=c=gray:s=16x16:d=0.1", "-vf", "lut3d=file="+filepath.Join(lutDir, "dlog_m.cube"), "-frames:v", "1", outImg)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg lut3d failed on stored normalized cube: %v\n%s", err, out)
		}
	}

	// Remove
	removed, err := c.RemoveLUT(probe.ColorProfileDLogM)
	if err != nil || !removed {
		t.Fatalf("RemoveLUT: removed=%v err=%v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(lutDir, "dlog_m.cube")); !os.IsNotExist(err) {
		t.Errorf("expected file removed, stat err = %v", err)
	}
	if got := c.lutPath(probe.ColorProfileDLogM, ""); got != "" {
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
	if got := c.lutPath(probe.ColorProfileDLogM, ""); got != "" {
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

	// Stale .bak / .tmp files are swept when SetLUTDir initializes.
	staleBak := filepath.Join(lutDir, "dlog_m.stale.bak")
	staleTmp := filepath.Join(lutDir, "dlog_m.stale.tmp")
	if err := os.WriteFile(staleBak, []byte("stale"), 0o600); err != nil {
		t.Fatalf("write stale bak: %v", err)
	}
	if err := os.WriteFile(staleTmp, []byte("stale"), 0o600); err != nil {
		t.Fatalf("write stale tmp: %v", err)
	}
	c.SetLUTDir(lutDir)
	for _, p := range []string{staleBak, staleTmp} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expected stale file %s swept by SetLUTDir, stat err = %v", p, err)
		}
	}
}

func TestLUTPathCameraFallback(t *testing.T) {
	c := New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	lutDir := filepath.Join(t.TempDir(), "luts")
	c.SetLUTDir(lutDir)
	const cam = "Osmo Pocket 3"

	if got := c.lutPath(probe.ColorProfileDLogM, cam); got != "" {
		t.Fatalf("neither LUT: lutPath = %q, want empty", got)
	}
	if _, _, err := c.SaveLUT(probe.ColorProfileDLogM, makeIdentityCube(2)); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(lutDir, "dlog_m.cube")
	if got := c.lutPath(probe.ColorProfileDLogM, cam); got != def {
		t.Fatalf("default only: lutPath = %q, want %q", got, def)
	}
	staged, err := c.StageSaveCameraLUT(probe.ColorProfileDLogM, cam, "pocket3.cube", makeIdentityCube(2))
	if err != nil {
		t.Fatal(err)
	}
	staged.Commit()
	got := c.lutPath(probe.ColorProfileDLogM, cam)
	if got == def || filepath.Dir(got) != filepath.Join(lutDir, "dlog_m") {
		t.Fatalf("camera LUT: lutPath = %q", got)
	}
	if other := c.lutPath(probe.ColorProfileDLogM, "Osmo Action 4"); other != def {
		t.Errorf("other camera: lutPath = %q, want default", other)
	}
	if staged.Status.Camera != cam || staged.Status.FileName != "pocket3.cube" {
		t.Errorf("status = %+v", staged.Status)
	}

	// The listing reports the default and the camera LUT with the uploaded name.
	var camStatus *LUTStatus
	for _, st := range c.ListLUTs() {
		if st.Camera == cam {
			camStatus = &st
		}
	}
	if camStatus == nil || !camStatus.Configured || camStatus.FileName != "pocket3.cube" {
		t.Fatalf("ListLUTs camera entry = %+v", camStatus)
	}

	rm, removed, err := c.StageRemoveCameraLUT(probe.ColorProfileDLogM, cam)
	if err != nil || !removed {
		t.Fatalf("StageRemoveCameraLUT: %v %v", removed, err)
	}
	rm.Commit()
	if got := c.lutPath(probe.ColorProfileDLogM, cam); got != def {
		t.Errorf("after remove: lutPath = %q, want default", got)
	}
}

func TestCameraLUTPathsStayInsideProfileDir(t *testing.T) {
	c := New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	lutDir := filepath.Join(t.TempDir(), "luts")
	c.SetLUTDir(lutDir)
	profileDir := filepath.Join(lutDir, "dlog_m")
	for _, cam := range []string{"../../etc/passwd", "a/b", "..", "Kamera Äü 相机", `a\b`} {
		staged, err := c.StageSaveCameraLUT(probe.ColorProfileDLogM, cam, "../../evil.cube", makeIdentityCube(2))
		if err != nil {
			t.Fatalf("%q: %v", cam, err)
		}
		staged.Commit()
		p := c.lutPath(probe.ColorProfileDLogM, cam)
		if p == "" || filepath.Dir(p) != profileDir {
			t.Errorf("%q: path %q not directly inside %q", cam, p, profileDir)
		}
		if staged.Status.FileName != "evil.cube" {
			t.Errorf("%q: upload name = %q", cam, staged.Status.FileName)
		}
	}
	// Nothing was written anywhere but the two LUT directories.
	err := filepath.WalkDir(filepath.Dir(lutDir), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Dir(p) != profileDir {
			t.Errorf("stray file %s", p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "  ", "a\nb", strings.Repeat("x", 129)} {
		if _, err := ValidateLUTCamera(bad); err == nil {
			t.Errorf("ValidateLUTCamera(%q) accepted", bad)
		}
	}
}

func TestCameraLUTInvalidLeavesNoFile(t *testing.T) {
	c := New(t.TempDir(), storage.NewGuard(nil), probe.New(), 0)
	lutDir := filepath.Join(t.TempDir(), "luts")
	c.SetLUTDir(lutDir)
	if _, err := c.StageSaveCameraLUT(probe.ColorProfileDLogM, "Cam", "x.cube", []byte("not a cube")); !errors.Is(err, ErrInvalidLUT) {
		t.Fatalf("err = %v, want ErrInvalidLUT", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(lutDir, "dlog_m")); len(entries) != 0 {
		t.Errorf("leftover files: %v", entries)
	}
}
