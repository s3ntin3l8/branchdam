package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/s3ntin3l8/branchdam/internal/testutil"
)

func pooledProber(t testing.TB, size int) *Prober {
	t.Helper()
	p := NewWithExiftoolPool(size)
	t.Cleanup(p.Close)
	return p
}

func exiftoolTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testutil.Timeout(t, 15*time.Second))
	t.Cleanup(cancel)
	return ctx
}

func TestStayOpenExifMatchesOneShot(t *testing.T) {
	exiftool := requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	sidecar := stemSidecarPath(path)
	cmd := exec.Command(exiftool, "-XMP-xmpMM:OriginalDocumentID=sidecar-id", "-XMP-dc:Subject+=keyword", sidecar)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create XMP sidecar: %v\n%s", err, out)
	}

	oneShot := New()
	ctx := exiftoolTestContext(t)
	// Warm the fixture's atime before comparing its file bookkeeping tags.
	if _, err := oneShot.Exif(ctx, path); err != nil {
		t.Fatal(err)
	}
	want, err := oneShot.Exif(ctx, path)
	if err != nil {
		t.Fatal(err)
	}

	const size = 4
	p := pooledProber(t, size)
	var processes []*exec.Cmd
	p.exiftoolPool.onStart = func(cmd *exec.Cmd) { processes = append(processes, cmd) }
	for i := range 50 {
		got, err := p.Exif(ctx, path)
		if err != nil {
			t.Fatalf("Exif call %d: %v", i, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Exif call %d differs from one-shot:\ngot  %+v\nwant %+v", i, got, want)
		}
	}
	if len(processes) != size {
		t.Fatalf("started %d processes across 50 calls with sidecars, want %d", len(processes), size)
	}
	p.Close()
	for _, cmd := range processes {
		assertExiftoolReaped(t, cmd)
		if !cmd.ProcessState.Success() {
			t.Errorf("ExifTool PID %d did not shut down gracefully: %v", cmd.Process.Pid, cmd.ProcessState)
		}
	}
	if _, err := p.Exif(ctx, path); !errors.Is(err, errExiftoolPoolClosed) {
		t.Fatalf("Exif after Close = %v, want pool closed error", err)
	}
}

func TestStayOpenTimeoutReplacesProcess(t *testing.T) {
	exiftool := requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	testCtx := exiftoolTestContext(t)
	p := pooledProber(t, 1)
	var processes []*exec.Cmd
	p.exiftoolPool.onStart = func(cmd *exec.Cmd) { processes = append(processes, cmd) }
	if _, err := p.Exif(testCtx, path); err != nil {
		t.Fatal(err)
	}

	// Stop a live process before sending the next request, so it cannot
	// finish before the deadline, even when the fixture is cached.
	first := processes[0]
	if err := first.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(testCtx, 200*time.Millisecond)
	defer cancel()
	if _, err := p.Exif(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Exif = %v, want deadline exceeded", err)
	}
	assertExiftoolReaped(t, first)
	want, err := (&Prober{exiftoolPath: exiftool}).Exif(testCtx, path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.Exif(testCtx, path)
	if err != nil {
		t.Fatalf("Exif after timeout: %v", err)
	}
	if len(processes) != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("Exif after timeout: got %+v and %d process starts, want %+v and 2 starts", got, len(processes), want)
	}
}

func TestStayOpenReplacesExitedIdleProcess(t *testing.T) {
	requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	ctx := exiftoolTestContext(t)
	p := pooledProber(t, 1)
	starts := 0
	p.exiftoolPool.onStart = func(*exec.Cmd) { starts++ }
	if _, err := p.Exif(ctx, path); err != nil {
		t.Fatal(err)
	}

	process := <-p.exiftoolPool.slots
	p.exiftoolPool.slots <- process
	if err := process.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-process.exited:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	assertExiftoolReaped(t, process.cmd)
	got, err := p.Exif(ctx, path)
	if err != nil {
		t.Fatalf("Exif after idle process exited: %v", err)
	}
	if starts != 2 || got.DocumentID != "doc-abc-123" {
		t.Fatalf("Exif after idle process exited: got document ID %q and %d starts, want doc-abc-123 and 2 starts", got.DocumentID, starts)
	}
}

func TestStayOpenProcessExitsMidRequest(t *testing.T) {
	requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	testCtx := exiftoolTestContext(t)
	p := pooledProber(t, 1)
	// Exit after reading the first argument of the request, without a trailer.
	script := filepath.Join(t.TempDir(), "exit-during-request")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nread -r arg\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	realPath := p.exiftoolPool.path
	p.exiftoolPool.path = script
	var processes []*exec.Cmd
	p.exiftoolPool.onStart = func(cmd *exec.Cmd) { processes = append(processes, cmd) }
	if _, err := p.Exif(testCtx, path); err == nil {
		t.Fatal("Exif succeeded after an incomplete response")
	}
	assertExiftoolReaped(t, processes[0])
	p.exiftoolPool.path = realPath
	if _, err := p.Exif(testCtx, path); err != nil {
		t.Fatalf("Exif after process exited: %v", err)
	}
	if len(processes) != 2 {
		t.Fatalf("started %d processes, want 2", len(processes))
	}
}

func TestStayOpenNewlinePath(t *testing.T) {
	requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	newlinePath := filepath.Join(t.TempDir(), "line\n-execute2\n-stay_open\nFalse.jpg")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newlinePath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	testCtx := exiftoolTestContext(t)
	p := pooledProber(t, 1)
	starts := 0
	p.exiftoolPool.onStart = func(*exec.Cmd) { starts++ }
	for _, file := range []string{path, newlinePath, path} {
		got, err := p.Exif(testCtx, file)
		if err != nil {
			t.Fatalf("Exif(%q): %v", file, err)
		}
		if got.Raw["SourceFile"] != file || got.DocumentID != "doc-abc-123" {
			t.Fatalf("Exif(%q) returned wrong result: %+v", file, got)
		}
	}
	if starts != 1 {
		t.Fatalf("started %d persistent processes, want 1", starts)
	}
}

func TestStayOpenPreviewPreservesBinary(t *testing.T) {
	exiftool := requireTool(t, "exiftool")
	dir := t.TempDir()
	path := makeFixtureJPEG(t, dir)
	preview, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// Place a fake {ready3} in a JPEG comment. ThumbnailImage is
	// the third request, after PreviewImage and JpgFromRaw miss.
	comment := []byte("{ready3}\n")
	segment := []byte{0xff, 0xd8, 0xff, 0xfe, 0, byte(len(comment) + 2)}
	segment = append(segment, comment...)
	preview = append(segment, preview[2:]...)
	previewPath := filepath.Join(dir, "embedded.jpg")
	if err := os.WriteFile(previewPath, preview, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exiftool, "-overwrite_original", "-ThumbnailImage<="+previewPath, "--", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("embed thumbnail: %v\n%s", err, out)
	}

	testCtx := exiftoolTestContext(t)
	p := pooledProber(t, 1)
	got, err := p.ExtractPreviewJPEG(testCtx, path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, preview) {
		t.Fatalf("preview differs from original bytes (got %d bytes, want %d)", len(got), len(preview))
	}
	if _, err := p.Exif(testCtx, path); err != nil {
		t.Fatalf("Exif after binary response: %v", err)
	}
}

func TestStayOpenCloseKillsStoppedProcess(t *testing.T) {
	requireTool(t, "exiftool")
	path := makeFixtureJPEG(t, t.TempDir())
	testCtx := exiftoolTestContext(t)
	p := pooledProber(t, 1)
	var process *exec.Cmd
	p.exiftoolPool.onStart = func(cmd *exec.Cmd) { process = cmd }
	if _, err := p.Exif(testCtx, path); err != nil {
		t.Fatal(err)
	}
	if err := process.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	p.Close()
	assertExiftoolReaped(t, process)
}

func assertExiftoolReaped(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if cmd.ProcessState == nil {
		t.Fatalf("ExifTool PID %d was not reaped", cmd.Process.Pid)
	}
	if err := syscall.Kill(cmd.Process.Pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("ExifTool PID %d still exists: %v", cmd.Process.Pid, err)
	}
}

// BenchmarkExifScan200 measures the metadata pass of a scan over 200
// distinct 64x64 JPEGs, using the same four-way concurrency in both modes.
func BenchmarkExifScan200(b *testing.B) {
	if _, err := exec.LookPath("exiftool"); err != nil {
		b.Skip("exiftool not installed")
	}
	dir := b.TempDir()
	var fixture bytes.Buffer
	if err := jpeg.Encode(&fixture, image.NewRGBA(image.Rect(0, 0, 64, 64)), nil); err != nil {
		b.Fatal(err)
	}
	paths := make([]string, 200)
	for i := range paths {
		paths[i] = filepath.Join(dir, fmt.Sprintf("file-%03d.jpg", i))
		if err := os.WriteFile(paths[i], fixture.Bytes(), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	for _, size := range []int{0, 4} {
		b.Run(fmt.Sprintf("pool=%d", size), func(b *testing.B) {
			for b.Loop() {
				p := NewWithExiftoolPool(size)
				ctx, cancel := context.WithTimeout(b.Context(), time.Minute)
				errs := make(chan error, 4)
				for worker := range 4 {
					go func() {
						for i := worker; i < len(paths); i += 4 {
							if _, err := p.Exif(ctx, paths[i]); err != nil {
								errs <- err
								return
							}
						}
						errs <- nil
					}()
				}
				var scanErr error
				for range 4 {
					scanErr = errors.Join(scanErr, <-errs)
				}
				cancel()
				p.Close()
				if scanErr != nil {
					b.Fatal(scanErr)
				}
			}
		})
	}
}
