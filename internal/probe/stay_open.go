package probe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errExiftoolPoolClosed = errors.New("exiftool pool closed")

type exiftoolResponse struct {
	stdout []byte
	stderr string
	status int
}

type exiftoolPool struct {
	path    string
	slots   chan *stayOpen // nil slots start lazily on checkout
	closing chan struct{}
	once    sync.Once
	onStart func(*exec.Cmd) // test hook, set before the first checkout
}

func newExiftoolPool(path string, size int) *exiftoolPool {
	p := &exiftoolPool{
		path: path, slots: make(chan *stayOpen, size), closing: make(chan struct{}),
	}
	for range size {
		p.slots <- nil
	}
	return p
}

func (p *exiftoolPool) run(ctx context.Context, options []string, path string, maxOutput int) (exiftoolResponse, error) {
	var process *stayOpen
	select {
	case <-ctx.Done():
		return exiftoolResponse{}, ctx.Err()
	case <-p.closing:
		return exiftoolResponse{}, errExiftoolPoolClosed
	case process = <-p.slots:
	}
	defer func() { p.slots <- process }()

	// A slot and a cancellation can both be ready in the select above.
	if err := ctx.Err(); err != nil {
		return exiftoolResponse{}, err
	}
	select {
	case <-p.closing:
		return exiftoolResponse{}, errExiftoolPoolClosed
	default:
	}
	if process != nil {
		select {
		case <-process.exited:
			process.closePipes()
			process = nil
		default:
		}
	}
	if process == nil {
		var err error
		process, err = startStayOpen(p.path)
		if err != nil {
			return exiftoolResponse{}, err
		}
		if p.onStart != nil {
			p.onStart(process.cmd)
		}
	}
	response, err := process.run(ctx, p.closing, options, path, maxOutput)
	if err != nil {
		// run has already killed and reaped this process. Its pipes may
		// contain a partial response and must never carry another request.
		process = nil
	}
	return response, err
}

func (p *exiftoolPool) close() {
	p.once.Do(func() {
		close(p.closing)
		var wg sync.WaitGroup
		for range cap(p.slots) {
			if process := <-p.slots; process != nil {
				wg.Go(process.close)
			}
		}
		wg.Wait()
	})
}

type stayOpen struct {
	cmd         *exec.Cmd
	exited      chan struct{}
	stdin       *os.File
	stdout      *os.File
	stderr      *os.File
	output      *bufio.Reader
	diagnostics *bufio.Reader
	requestID   uint64
}

func startStayOpen(path string) (*stayOpen, error) {
	// Own the pipe ends so Wait can reap an idle child that exits without
	// closing the parent's readers while a request is draining them.
	cmd := exec.Command(path, "-stay_open", "True", "-@", "-") //nolint:noctx // long-lived process shared across requests; Close ends it
	var childEnds, parentEnds []*os.File
	started := false
	defer func() {
		for _, file := range childEnds {
			_ = file.Close()
		}
		if !started {
			for _, file := range parentEnds {
				_ = file.Close()
			}
		}
	}()
	openPipe := func(childReads bool) (parent, child *os.File, err error) {
		read, write, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		parent, child = read, write
		if childReads {
			parent, child = write, read
		}
		parentEnds = append(parentEnds, parent)
		childEnds = append(childEnds, child)
		return parent, child, nil
	}

	stdin, childStdin, err := openPipe(true)
	if err != nil {
		return nil, err
	}
	stdout, childStdout, err := openPipe(false)
	if err != nil {
		return nil, err
	}
	stderr, childStderr, err := openPipe(false)
	if err != nil {
		return nil, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = childStdin, childStdout, childStderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	started = true
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return &stayOpen{
		cmd: cmd, exited: exited, stdin: stdin, stdout: stdout, stderr: stderr,
		output: bufio.NewReader(stdout), diagnostics: bufio.NewReader(stderr),
	}, nil
}

func (p *stayOpen) closePipes() {
	_ = p.stdin.Close()
	_ = p.stdout.Close()
	_ = p.stderr.Close()
}

func (p *stayOpen) run(ctx context.Context, closing <-chan struct{}, options []string, path string, maxOutput int) (exiftoolResponse, error) {
	p.requestID++
	id := strconv.FormatUint(p.requestID, 10)
	// -b emits raw bytes immediately before the trailer, with no newline
	// required. Pair {readyN} with an unpredictable -echo3 marker so
	// marker-like bytes already in the image cannot terminate the frame.
	marker := "branchdam-" + rand.Text()
	request := "-echo3\n" + marker + "\n-echo4\n" + marker + ":${status}\n" +
		strings.Join(options, "\n") + "\n" + path + "\n-execute" + id + "\n"
	trailer := []byte(marker + "\n{ready" + id + "}\n")

	var response exiftoolResponse
	// Drain both pipes concurrently. A large diagnostic must not fill
	// stderr and prevent ExifTool from finishing its stdout response.
	results := make(chan error, 2)
	go func() {
		_, err := io.WriteString(p.stdin, request)
		if err == nil {
			response.stdout, err = readExiftoolOutput(p.output, trailer, maxOutput)
		}
		results <- err
	}()
	go func() {
		var err error
		response.stderr, response.status, err = readExiftoolStatus(p.diagnostics, marker+":")
		results <- err
	}()

	var err error
	pending := 2
	for pending > 0 && err == nil {
		select {
		case <-ctx.Done():
			err = ctx.Err()
		case <-closing:
			err = errExiftoolPoolClosed
		case err = <-results:
			pending--
		}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
	}
	if err != nil {
		_ = p.cmd.Process.Kill()
		p.closePipes()
		for range pending {
			<-results
		}
		<-p.exited
		return exiftoolResponse{}, err
	}
	return response, nil
}

// readExiftoolOutput reads one response up to trailer. A payload over limit
// bytes is refused with ErrExiftoolOutputTooLarge and leaves the rest of it
// unread, so the caller must discard the process.
func readExiftoolOutput(reader *bufio.Reader, trailer []byte, limit int) ([]byte, error) {
	var output []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return nil, fmt.Errorf("read exiftool stdout: %w", err)
		}
		output = append(output, chunk...)
		if len(output)-len(trailer) > limit {
			return nil, ErrExiftoolOutputTooLarge
		}
		if bytes.HasSuffix(output, trailer) {
			return output[:len(output)-len(trailer)], nil
		}
	}
}

func readExiftoolStatus(reader *bufio.Reader, marker string) (string, int, error) {
	var diagnostics strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", 0, fmt.Errorf("read exiftool stderr: %w", err)
		}
		if status, ok := strings.CutPrefix(line, marker); ok {
			code, err := strconv.Atoi(strings.TrimRight(status, "\r\n"))
			return diagnostics.String(), code, err
		}
		diagnostics.WriteString(line)
	}
}

func (p *stayOpen) close() {
	// An idle process has consumed the preceding request, so this short
	// command fits in its empty stdin pipe even if it has stopped reading.
	_, _ = io.WriteString(p.stdin, "-stay_open\nFalse\n")
	defer p.closePipes()
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-p.exited:
	case <-timer.C:
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
}
