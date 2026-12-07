package socks5tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	stdlog "log"
	"net"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/things-go/go-socks5"
	"warp-server/pkg/log"
)

type asyncCloseConn struct {
	net.Conn
	closeOnce sync.Once
}

func (c *asyncCloseConn) Close() error {
	c.closeOnce.Do(func() {
		go func(raw net.Conn) {
			_ = raw.Close()
		}(c.Conn)
	})
	return nil
}

func (c *asyncCloseConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

type asyncCloseListener struct {
	net.Listener
}

func (l *asyncCloseListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &asyncCloseConn{Conn: conn}, nil
}

// Repository manages an in-process multi-goroutine SOCKS5 server.
type Repository struct {
	tunnelAddress string
	checkTimeout  time.Duration

	mu         sync.Mutex
	listener   net.Listener
	listenAddr string
	running    bool
}

func NewRepository(tunnelAddress string, checkTimeout time.Duration) *Repository {
	if checkTimeout <= 0 {
		checkTimeout = 10 * time.Second
	}
	return &Repository{
		tunnelAddress: tunnelAddress,
		checkTimeout:  checkTimeout,
	}
}

// Addr returns the actual bound address (useful when tunnelAddress uses port :0 in tests).
func (r *Repository) Addr() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listenAddr != "" {
		return r.listenAddr
	}
	return r.tunnelAddress
}

func (r *Repository) StartTunnel(_ string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.running {
		return os.Getpid(), nil
	}

	ln, err := net.Listen("tcp", r.tunnelAddress)
	if err != nil {
		return 0, fmt.Errorf("failed to listen on %s: %w", r.tunnelAddress, err)
	}

	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	srv := socks5.NewServer(
		socks5.WithDial(func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &asyncCloseConn{Conn: conn}, nil
		}),
		socks5.WithLogger(socks5.NewLogger(stdlog.New(io.Discard, "", 0))),
	)

	r.listener = ln
	r.listenAddr = ln.Addr().String()
	r.running = true

	go func(listener net.Listener) {
		err := srv.Serve(&asyncCloseListener{Listener: listener})
		r.mu.Lock()
		if r.listener == listener {
			r.running = false
			r.listener = nil
			r.listenAddr = ""
		}
		r.mu.Unlock()
		if err != nil && !errors.Is(err, net.ErrClosed) {
			log.Info().Msg("SOCKS5", fmt.Sprintf("server stopped with error: %v", err))
		}
	}(ln)

	return os.Getpid(), nil
}

func (r *Repository) IsRunning(_ int) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running, nil
}

func (r *Repository) GetPID() (int, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return 0, false, nil
	}
	return os.Getpid(), true, nil
}

func (r *Repository) StopTunnel(_ int) error {
	r.mu.Lock()
	ln := r.listener
	r.listener = nil
	r.listenAddr = ""
	r.running = false
	r.mu.Unlock()

	if ln != nil {
		return ln.Close()
	}
	return nil
}

func (r *Repository) CheckHealth() (bool, error) {
	proxyURL, err := url.Parse(fmt.Sprintf("socks5://%s", r.Addr()))
	if err != nil {
		return false, err
	}

	transport := &http.Transport{
		Proxy: http.ProxyURL(proxyURL),
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: transport,
	}

	resp, err := client.Get("https://ya.ru")
	if err != nil {
		return false, fmt.Errorf("запрос через туннель не удался: %w", err)
	}
	defer resp.Body.Close()

	return resp.StatusCode == 200, nil
}

func (r *Repository) CheckHealthTCP() (bool, error) {
	timeout := r.checkTimeout
	if timeout > 5*time.Second {
		timeout = 5 * time.Second
	}

	conn, err := net.DialTimeout("tcp", r.Addr(), timeout)
	if err != nil {
		return false, nil
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(timeout))

	// SOCKS5 greeting: version 5, 1 auth method, 0x00 (no authentication)
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return false, nil
	}

	resp := make([]byte, 2)
	if _, err := io.ReadFull(conn, resp); err != nil {
		return false, nil
	}

	return resp[0] == 0x05 && resp[1] == 0x00, nil
}
