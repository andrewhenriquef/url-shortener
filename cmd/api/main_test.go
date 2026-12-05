package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if os.Getenv("RUN_API") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	opsRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("GET /healthz status = %d, want %d", rec.Code, http.StatusOK)
	}
	if rec.Body.String() != "ok" {
		t.Fatalf("body = %q, want %q", rec.Body.String(), "ok")
	}
}

func TestRoot(t *testing.T) {
	rec := httptest.NewRecorder()
	apiRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("GET / status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	const want = `{"service":"url-shortener"}`
	if rec.Body.String() != want {
		t.Fatalf("body = %q, want %q", rec.Body.String(), want)
	}
}

func TestProbeIsNotServedOnThePublicRouter(t *testing.T) {
	rec := httptest.NewRecorder()
	apiRouter().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if rec.Body.String() == "ok" {
		t.Fatal("public router returned the probe body")
	}
}

func TestMetricsRouteIsNotRegistered(t *testing.T) {
	for _, router := range []http.Handler{opsRouter(), apiRouter()} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	}
}

func TestProcessAnswersBothPortsAndStopsOnSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			httpAddr := freeAddr(t)
			metricsAddr := freeAddr(t)
			proc := startAPI(t, httpAddr, metricsAddr)

			root := getReady(t, "http://"+httpAddr+"/", proc.logs)
			if root.StatusCode != http.StatusOK {
				t.Fatalf("GET / status = %d, want 200", root.StatusCode)
			}
			if got := root.Header.Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", got)
			}
			if root.Body != `{"service":"url-shortener"}` {
				t.Fatalf("GET / body = %q", root.Body)
			}

			probe := getReady(t, "http://"+metricsAddr+"/healthz", proc.logs)
			if probe.StatusCode != http.StatusOK || probe.Body != "ok" {
				t.Fatalf("probe = %d %q, want 200 ok", probe.StatusCode, probe.Body)
			}

			if err := proc.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if code := waitExit(t, proc, 5*time.Second); code != 0 {
				t.Fatalf("exit = %d, want 0\n%s", code, proc.logs.String())
			}
			out := proc.logs.String()
			if !strings.Contains(out, `"msg":"listening"`) || !strings.Contains(out, `"msg":"shutting down"`) {
				t.Fatalf("logs missing listen or shutdown lines:\n%s", out)
			}
			if strings.Contains(out, `"msg":"server failed"`) {
				t.Fatalf("closed server was treated as a listen failure:\n%s", out)
			}
			if _, err := http.Get("http://" + httpAddr + "/"); err == nil {
				t.Fatal("api still accepted a request after shutdown")
			}
		})
	}
}

func TestShutdownTimesOutWhileARequestIsOpen(t *testing.T) {
	httpAddr := freeAddr(t)
	metricsAddr := freeAddr(t)
	proc := startAPI(t, httpAddr, metricsAddr)
	_ = getReady(t, "http://"+metricsAddr+"/healthz", proc.logs)

	conn, err := net.Dial("tcp", httpAddr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	// net/http waits for this body before it writes the response. The body never
	// arrives, so the connection stays active and Shutdown hits its 10s deadline.
	req := "GET / HTTP/1.1\r\nHost: " + httpAddr + "\r\nContent-Length: 20\r\n\r\n"
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Read(make([]byte, 64)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("server answered or failed before the body arrived: %v", err)
	}

	started := time.Now()
	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	probe := getReady(t, "http://"+metricsAddr+"/healthz", proc.logs)
	if probe.StatusCode != http.StatusOK || probe.Body != "ok" {
		t.Fatalf("ops during api shutdown = %d %q", probe.StatusCode, probe.Body)
	}
	if _, err := http.Get("http://" + httpAddr + "/"); err == nil {
		t.Fatal("api listener stayed open during shutdown")
	}
	code := waitExit(t, proc, 15*time.Second)
	elapsed := time.Since(started)
	out := proc.logs.String()
	if code != 0 {
		t.Fatalf("exit = %d, want 0\n%s", code, out)
	}
	if elapsed < 8*time.Second || elapsed >= 12*time.Second {
		t.Fatalf("exited in %s, want the 10s shutdown deadline\n%s", elapsed, out)
	}
	if !strings.Contains(out, `"msg":"shutdown failed"`) || !strings.Contains(out, httpAddr) {
		t.Fatalf("logs missing shutdown failed for %s:\n%s", httpAddr, out)
	}
	if !strings.Contains(out, "context deadline exceeded") {
		t.Fatalf("logs missing deadline error:\n%s", out)
	}
	if strings.Contains(out, `"msg":"server failed"`) {
		t.Fatalf("shutdown timeout was logged as a listen failure:\n%s", out)
	}
	if _, err := http.Get("http://" + httpAddr + "/"); err == nil {
		t.Fatal("api still accepted a request after shutdown")
	}
	if _, err := http.Get("http://" + metricsAddr + "/healthz"); err == nil {
		t.Fatal("ops still accepted a request after shutdown")
	}
}

func TestListenFailureExitsWithoutShutdown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	proc := startAPI(t, ln.Addr().String(), freeAddr(t))
	code := waitExit(t, proc, 5*time.Second)
	out := proc.logs.String()
	if code != 1 {
		t.Fatalf("exit = %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, `"msg":"server failed"`) {
		t.Fatalf("logs missing server failed:\n%s", out)
	}
	if strings.Contains(out, `"msg":"shutting down"`) {
		t.Fatalf("listen failure ran shutdown:\n%s", out)
	}
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

type apiProc struct {
	cmd  *exec.Cmd
	logs *lockedBuf
	wait func() error
}

func startAPI(t *testing.T, httpAddr, metricsAddr string) *apiProc {
	t.Helper()
	// argv[0] is this test binary. Re-exec it so main can os.Exit without ending the test.
	cmd := exec.Command(os.Args[0], "-test.run=^$") // #nosec G204 G702 -- re-exec the current test binary
	cmd.Env = envOverride(
		"RUN_API=1",
		"HTTP_ADDR="+httpAddr,
		"METRICS_ADDR="+metricsAddr,
	)
	logs := &lockedBuf{}
	cmd.Stdout = logs
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	var waitErr error
	proc := &apiProc{
		cmd:  cmd,
		logs: logs,
		wait: func() error {
			once.Do(func() { waitErr = cmd.Wait() })
			return waitErr
		},
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = proc.wait()
	})
	return proc
}

func envOverride(pairs ...string) []string {
	skip := make(map[string]bool, len(pairs))
	out := make([]string, 0, len(os.Environ())+len(pairs))
	for _, p := range pairs {
		k, _, _ := strings.Cut(p, "=")
		skip[k] = true
		out = append(out, p)
	}
	for _, e := range os.Environ() {
		k, _, _ := strings.Cut(e, "=")
		if !skip[k] {
			out = append(out, e)
		}
	}
	return out
}

type httpResult struct {
	StatusCode int
	Header     http.Header
	Body       string
}

func getReady(t *testing.T, rawURL string, logs *lockedBuf) httpResult {
	t.Helper()
	target, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	if target.Scheme != "http" || target.Hostname() != "127.0.0.1" {
		t.Fatalf("refusing non-loopback url %q", rawURL)
	}
	deadline := time.Now().Add(3 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			last = err
			time.Sleep(15 * time.Millisecond)
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		closeErr := resp.Body.Close()
		cancel()
		if readErr != nil && (errors.Is(readErr, context.DeadlineExceeded) || !time.Now().Before(deadline)) {
			last = readErr
			time.Sleep(15 * time.Millisecond)
			continue
		}
		if readErr != nil {
			t.Fatal(readErr)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		return httpResult{StatusCode: resp.StatusCode, Header: resp.Header, Body: string(body)}
	}
	t.Fatalf("%s not ready: %v\n%s", rawURL, last, logs.String())
	return httpResult{}
}

func waitExit(t *testing.T, proc *apiProc, timeout time.Duration) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- proc.wait() }()
	select {
	case err := <-done:
		if err == nil {
			return 0
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		t.Fatal(err)
	case <-time.After(timeout):
		t.Fatal("timed out waiting for process")
	}
	return -1
}
