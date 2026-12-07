package tunnel

import (
	"context"
	"testing"
	"time"

	"warp-server/internal/repositories/socks5tunnel"
)

func TestSetupSSHKeySkippedWhenNilRepo(t *testing.T) {
	repo := socks5tunnel.NewRepository("127.0.0.1:0", 2*time.Second)
	svc := NewService("", "", nil, repo)

	if err := svc.SetupSSHKey(); err != nil {
		t.Fatalf("expected SetupSSHKey to be no-op with nil sshKeysRepository, got: %v", err)
	}
}

func TestStartAndStopTunnelWithSocks5(t *testing.T) {
	repo := socks5tunnel.NewRepository("127.0.0.1:0", 2*time.Second)
	svc := NewService("", "", nil, repo)

	if err := svc.StartTunnel(); err != nil {
		t.Fatalf("StartTunnel failed: %v", err)
	}

	pid, ok, err := svc.GetTunnelPID()
	if err != nil || !ok || pid <= 0 {
		t.Fatalf("expected running tunnel pid, got pid=%d ok=%v err=%v", pid, ok, err)
	}

	if err := svc.StopTunnel(context.Background(), pid); err != nil {
		t.Fatalf("StopTunnel failed: %v", err)
	}

	if _, ok, err := svc.GetTunnelPID(); err != nil || ok {
		t.Fatalf("expected stopped tunnel, got ok=%v err=%v", ok, err)
	}
}
