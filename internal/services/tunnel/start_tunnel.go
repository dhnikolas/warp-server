package tunnel

import (
	"fmt"
	"time"
	"warp-server/pkg/log"
)

func (s *Service) StartTunnel() error {
	pid, ok, err := s.sshTunnelRepository.GetPID()
	if err != nil {
		return fmt.Errorf("cannot get PID %s", err)
	}
	justStarted := false
	if !ok {
		log.Info().Msg("Main", "Starting tunnel...")
		pid, err = s.sshTunnelRepository.StartTunnel(s.privateKeyPath)
		if err != nil {
			return fmt.Errorf("cannot start tunnel %s", err)
		}
		log.Info().Msg("Main", "Starting tunnel success!")
		justStarted = true
	}

	// Poll readiness briefly after startup so both instant go-socks5 and slower ssh -D pass reliably.
	attempts := 1
	if justStarted {
		attempts = 15 // up to ~3s (15 * 200ms)
	}
	for i := 0; i < attempts; i++ {
		ok, err = s.sshTunnelRepository.CheckHealthTCP()
		if err != nil {
			return fmt.Errorf("cannot check health %s", err)
		}
		if ok {
			return nil
		}
		if i+1 < attempts {
			time.Sleep(200 * time.Millisecond)
		}
	}

	log.Info().Msg("Main", "trying to stop tunnel...")
	err = s.sshTunnelRepository.StopTunnel(pid)
	if err != nil {
		return fmt.Errorf("trying to restart tunnel, cannot stop tunnel %s", err)
	}
	return fmt.Errorf("tunnel health check failed")
}
