package socks5tunnel

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/proxy"
)

func TestLifecycleAndHealthCheck(t *testing.T) {
	repo := NewRepository("127.0.0.1:0", 2*time.Second)

	if pid, ok, err := repo.GetPID(); err != nil || ok || pid != 0 {
		t.Fatalf("expected not running initially, got pid=%d ok=%v err=%v", pid, ok, err)
	}

	pid, err := repo.StartTunnel("")
	if err != nil {
		t.Fatalf("StartTunnel failed: %v", err)
	}
	if pid <= 0 {
		t.Fatalf("expected positive pid, got %d", pid)
	}
	t.Cleanup(func() { _ = repo.StopTunnel(pid) })

	// Idempotent second start
	pid2, err := repo.StartTunnel("")
	if err != nil || pid2 != pid {
		t.Fatalf("second StartTunnel should be idempotent: pid=%d err=%v", pid2, err)
	}

	running, err := repo.IsRunning(pid)
	if err != nil || !running {
		t.Fatalf("expected IsRunning=true, got running=%v err=%v", running, err)
	}

	ok, err := repo.CheckHealthTCP()
	if err != nil || !ok {
		t.Fatalf("expected CheckHealthTCP=true, got ok=%v err=%v", ok, err)
	}

	addr := repo.Addr()
	if err := repo.StopTunnel(pid); err != nil {
		t.Fatalf("StopTunnel failed: %v", err)
	}

	if _, ok, err := repo.GetPID(); err != nil || ok {
		t.Fatalf("expected not running after stop, got ok=%v err=%v", ok, err)
	}

	// Verify port is no longer accepting connections
	if conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatalf("expected listener %s to be closed after StopTunnel", addr)
	}
}

func TestProxyHTTPThroughSOCKS5(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello-via-socks5"))
	}))
	defer backend.Close()

	repo := NewRepository("127.0.0.1:0", 2*time.Second)
	pid, err := repo.StartTunnel("")
	if err != nil {
		t.Fatalf("StartTunnel failed: %v", err)
	}
	defer func() { _ = repo.StopTunnel(pid) }()

	proxyURL, err := url.Parse(fmt.Sprintf("socks5://%s", repo.Addr()))
	if err != nil {
		t.Fatalf("parse proxy url: %v", err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()

	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}
	resp, err := client.Get(backend.URL)
	if err != nil {
		t.Fatalf("HTTP GET via SOCKS5 failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "hello-via-socks5" {
		t.Fatalf("unexpected response: status=%d body=%q", resp.StatusCode, string(body))
	}
}

func TestProxyConcurrentRemoteFINStormDoesNotStallHealthyClients(t *testing.T) {
	// Mock server that immediately sends FIN upon accept (simulates broken 100.65.41.114:6379)
	finLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fin server: %v", err)
	}
	defer finLn.Close()
	go func() {
		for {
			c, err := finLn.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	// Healthy backend server
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer healthy.Close()

	repo := NewRepository("127.0.0.1:0", 2*time.Second)
	pid, err := repo.StartTunnel("")
	if err != nil {
		t.Fatalf("StartTunnel failed: %v", err)
	}
	defer func() { _ = repo.StopTunnel(pid) }()

	dialer, err := proxy.SOCKS5("tcp", repo.Addr(), nil, proxy.Direct)
	if err != nil {
		t.Fatalf("SOCKS5 dialer: %v", err)
	}

	// Launch 40 concurrent connections to the FIN-storming server
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn, err := dialer.Dial("tcp", finLn.Addr().String())
			if err != nil {
				return
			}
			buf := make([]byte, 16)
			_, _ = conn.Read(buf)
			_ = conn.Close()
		}()
	}

	// Simultaneously perform 15 healthy HTTP requests and verify none stall
	proxyURL, _ := url.Parse(fmt.Sprintf("socks5://%s", repo.Addr()))
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 3 * time.Second, Transport: transport}

	for i := 0; i < 15; i++ {
		start := time.Now()
		resp, err := client.Get(healthy.URL)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("healthy request #%d failed during FIN storm: %v", i, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		if elapsed > 500*time.Millisecond {
			t.Fatalf("healthy request #%d stalled for %v during FIN storm", i, elapsed)
		}
	}

	wg.Wait()
}

type slowCloseConn struct {
	net.Conn
	delay      time.Duration
	closeCalls atomic.Int32
	done       chan struct{}
}

func (s *slowCloseConn) Close() error {
	s.closeCalls.Add(1)
	time.Sleep(s.delay)
	close(s.done)
	return nil
}

func TestAsyncCloseConnDoesNotBlockAndCallsOnce(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	slow := &slowCloseConn{
		Conn:  c1,
		delay: 250 * time.Millisecond,
		done:  make(chan struct{}),
	}
	wrapped := &asyncCloseConn{Conn: slow}

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := wrapped.Close(); err != nil {
				t.Errorf("unexpected Close error: %v", err)
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)

	if elapsed > 50*time.Millisecond {
		t.Fatalf("asyncCloseConn.Close blocked for %v (expected non-blocking)", elapsed)
	}

	select {
	case <-slow.done:
	case <-time.After(1 * time.Second):
		t.Fatal("underlying Close did not complete asynchronously")
	}

	if got := slow.closeCalls.Load(); got != 1 {
		t.Fatalf("expected underlying Close to be called once, got %d", got)
	}
}

func TestBindErrorOnOccupiedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	repo := NewRepository(ln.Addr().String(), 2*time.Second)
	if _, err := repo.StartTunnel(""); err == nil {
		t.Fatal("expected StartTunnel to fail on already occupied port")
	}
}
