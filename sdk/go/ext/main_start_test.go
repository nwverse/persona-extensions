package ext

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startHelperEnv makes the test binary run Main instead of the tests: "http" is a program with HTTP, "held" one whose
// listen waits for the parent, "plain" one without HTTP.
const startHelperEnv = "PERSONA_SDK_TEST_MAIN_START"

// TestMainStartHelper is the program startProgram runs.
func TestMainStartHelper(t *testing.T) {
	mode := os.Getenv(startHelperEnv)
	if mode == "" {
		t.Skip("run by the TestMain… tests")
	}
	prog := Program{ID: "start", Version: "1.0.0"}
	if mode != "plain" {
		prog.HTTP = http.NotFoundHandler()
	}
	if mode == "held" {
		// 3 tells the parent that the program is about to listen, 4 ends when the parent lets it.
		reached, release, listen := os.NewFile(3, "reached"), os.NewFile(4, "release"), listenUnix
		listenUnix = func(path string) (net.Listener, error) {
			_ = reached.Close()
			_, _ = io.Copy(io.Discard, release)
			return listen(path)
		}
	}
	Main(prog)
	os.Exit(0) // nothing of the test framework's on stdout
}

// program is a child process that runs Main.
type program struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string // what it writes on stdout, closed at its end
	stderr *os.File
}

func startProgram(t *testing.T, mode, sock string, files ...*os.File) *program {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("SIGTERM, unix sockets and inherited files")
	}
	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stderr.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMainStartHelper$")
	cmd.Env = append(os.Environ(), startHelperEnv+"="+mode, "PERSONA_EXTENSION_SOCKET="+sock)
	cmd.Stderr, cmd.ExtraFiles = stderr, files
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	p := &program{t: t, cmd: cmd, stdin: stdin, lines: make(chan string, 8), stderr: stderr}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	go func() {
		defer close(p.lines)
		for sc := bufio.NewScanner(stdout); sc.Scan(); {
			p.lines <- sc.Text()
		}
	}()
	return p
}

func (p *program) initialize() {
	p.t.Helper()
	if _, err := io.WriteString(p.stdin, `{"id":"1","method":"initialize","params":{"protocol":1}}`+"\n"); err != nil {
		p.t.Fatal(err)
	}
}

// answered waits for the answer to initialize.
func (p *program) answered() {
	p.t.Helper()
	select {
	case l := <-p.lines:
		if !strings.Contains(l, `"id":"1"`) || !strings.Contains(l, `"result"`) {
			p.t.Fatalf("initialize answered %q (stderr: %s)", l, logOf(p.stderr))
		}
	case <-time.After(30 * time.Second):
		p.t.Fatalf("initialize not answered (stderr: %s)", logOf(p.stderr))
	}
}

// exits waits for the program's end and returns its exit code.
func (p *program) exits() int {
	p.t.Helper()
	for l := range p.lines { // until its stdout ends: Wait closes the pipe
		p.t.Errorf("unexpected on stdout: %q", l)
	}
	err := p.cmd.Wait()
	if exit := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exit) {
		p.t.Fatal(err)
	}
	return p.cmd.ProcessState.ExitCode()
}

// heldProgram starts a program whose listen waits until release is called, and returns once it is about to listen. A
// socket file that a killed run left is in its way.
func heldProgram(t *testing.T, before func(*program)) (p *program, sock string, release func()) {
	t.Helper()
	sock = filepath.Join(sockDir(t), "h.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	reached, childReached, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	childRelease, hold, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reached.Close(); _ = hold.Close() })
	p = startProgram(t, "held", sock, childReached, childRelease)
	_, _ = childReached.Close(), childRelease.Close()
	before(p)
	_ = reached.SetReadDeadline(time.Now().Add(30 * time.Second))
	if _, err := io.Copy(io.Discard, reached); err != nil {
		t.Fatalf("the program did not come to listen: %v (stderr: %s)", err, logOf(p.stderr))
	}
	return p, sock, func() { _ = hold.Close() }
}

// quiet checks that the held program neither answers nor ends. A program that would does so at once: the time only
// bounds how long a right one is watched, and a slow machine cannot fail it.
func (p *program) quiet() {
	p.t.Helper()
	select {
	case l, open := <-p.lines:
		p.t.Fatalf("before its socket listens, the program wrote %q (running: %v)", l, open)
	case <-time.After(time.Second):
	}
}

// The hub counts a program as up once initialize is answered, and connects to its socket then: the answer waits for
// the socket, and the first connection after it is accepted.
func TestMainListensBeforeItAnswersInitialize(t *testing.T) {
	p, sock, release := heldProgram(t, (*program).initialize)
	p.quiet()
	release()
	p.answered()
	resp, err := unixClient(sock).Get("http://ext/health")
	if err != nil {
		t.Fatalf("the first request after initialize was answered: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /health = %d", resp.StatusCode)
	}
	_ = p.stdin.Close()
	if code := p.exits(); code != 0 {
		t.Fatalf("exit %d after stdin closed (stderr: %s)", code, logOf(p.stderr))
	}
}

// rpc: none: nothing comes on stdin, which may be at its end before the socket listens. The program serves on until
// it is stopped.
func TestMainServesOnlyHTTPAfterStdinEnds(t *testing.T) {
	p, sock, release := heldProgram(t, func(p *program) { _ = p.stdin.Close() })
	p.quiet()
	release()
	waitHealthy(t, unixClient(sock))
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := p.exits(); code != 0 {
		t.Fatalf("exit %d after SIGTERM (stderr: %s)", code, logOf(p.stderr))
	}
}

// A program without HTTP needs no socket, and ends with stdin or a signal.
func TestMainWithoutHTTP(t *testing.T) {
	for name, stop := range map[string]func(*program) error{
		"stdin closed": func(p *program) error { return p.stdin.Close() },
		"sigterm":      func(p *program) error { return p.cmd.Process.Signal(syscall.SIGTERM) },
	} {
		t.Run(name, func(t *testing.T) {
			p := startProgram(t, "plain", "")
			p.initialize()
			p.answered()
			if err := stop(p); err != nil {
				t.Fatal(err)
			}
			if code := p.exits(); code != 0 {
				t.Fatalf("exit %d (stderr: %s)", code, logOf(p.stderr))
			}
		})
	}
}

// A program that cannot listen says why and exits 1. It does not answer initialize first: the hub would count it as up.
func TestMainEndsWhenItCannotListen(t *testing.T) {
	p := startProgram(t, "http", filepath.Join(sockDir(t), "missing", "h.sock"))
	p.initialize()
	if code := p.exits(); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if out := logOf(p.stderr); !strings.Contains(out, "listen unix") {
		t.Errorf("stderr = %q, want the listen error", out)
	}
}
