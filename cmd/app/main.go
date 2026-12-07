package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"syscall"
	"time"
	"warp-server/api"
	"warp-server/internal/config"
	"warp-server/internal/controllers"
	repoVPN "warp-server/internal/repositories/cisco"
	"warp-server/internal/repositories/packetfilter"
	"warp-server/internal/repositories/socks5tunnel"
	"warp-server/internal/repositories/sshkeys"
	"warp-server/internal/repositories/sshtunnel"
	"warp-server/internal/services/fw"
	"warp-server/internal/services/tunnel"
	"warp-server/internal/services/vpn"
	"warp-server/internal/ui"
	cl "warp-server/pkg/controlloop"
	"warp-server/pkg/log"

	"github.com/jroimartin/gocui"
)

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func main() {
	headlessFlag := flag.Bool("headless", false, "run without TUI (log to stdout)")
	sshTunnelFlag := flag.Bool("ssh-tunnel", false, "use legacy OpenSSH -D tunnel instead of built-in go-socks5")
	flag.Parse()

	currentUser, err := user.Current()
	if err != nil {
		panic(fmt.Sprintf("Cannot get current user: %v", err))
	}
	if currentUser.Gid == "0" || currentUser.Uid == "0" {
		panic("Don't run from root")
	}

	headless := *headlessFlag || !isTerminal(os.Stdout)

	var l *ui.LogWriter
	if headless {
		log.SetOutput(os.Stdout)
	} else {
		l = &ui.LogWriter{Logs: make(chan string, 100)}
		log.SetOutput(l)
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		panic(fmt.Errorf("Error loading config: %s ", err))
	}

	newResource := cl.NewResource("newResource")
	mc := &api.MainConfig{
		Resource: *newResource,
		Spec:     api.MainConfigSpec{},
	}

	homeDir, _ := os.UserHomeDir()
	sshDir := filepath.Join(homeDir, ".ssh")
	privateKeyPath := filepath.Join(sshDir, "id_rsa_warp")
	publicKeyPath := filepath.Join(sshDir, "id_rsa_warp.pub")

	var (
		sshKeysRepo tunnel.SSHKeysRepository
		tunnelRepo  tunnel.SSHTunnelRepository
		tunnelMode  string
	)
	if *sshTunnelFlag {
		tunnelMode = "ssh-tunnel"
		sshKeysRepo = sshkeys.NewRepository(cfg.LocalUsername, cfg.LocalHost, sshDir)
		tunnelRepo = sshtunnel.NewRepository(cfg.LocalUsername, cfg.LocalHost, cfg.TunnelAddress, cfg.TunnelCheckTimeout)
	} else {
		tunnelMode = "go-socks5"
		tunnelRepo = socks5tunnel.NewRepository(cfg.TunnelAddress, cfg.TunnelCheckTimeout)
	}

	vpnService := vpn.NewService(repoVPN.NewRepository(cfg.CiscoHost, cfg.CiscoUsername, cfg.CiscoPassword))
	fwService := fw.NewService(packetfilter.NewRepository(cfg.LocalPassword))
	tunnelService := tunnel.NewService(publicKeyPath, privateKeyPath, sshKeysRepo, tunnelRepo)

	conditionChannel := make(chan []cl.Condition, 100)

	mainController := controllers.NewMainReconcile(
		conditionChannel,
		vpnService,
		fwService,
		tunnelService,
	)

	memoryStorage := cl.NewMemoryStorage[*api.MainConfig](cl.WithCustomRateLimits(time.Second*3, time.Second*30))
	memoryStorage.Add(mc)

	mainLoop := cl.New[*api.MainConfig](mainController, memoryStorage, cl.WithLogger(log.NewLogger()))
	mainLoop.Run()
	log.Info().Msg("Main", fmt.Sprintf("Start run main loop (mode=%s)", tunnelMode))

	ctxExit, cancel := context.WithCancel(context.Background())

	var g *gocui.Gui
	if headless {
		go func() {
			for {
				select {
				case <-ctxExit.Done():
					return
				case conds := <-conditionChannel:
					for _, c := range conds {
						log.Info().Msg("Condition", fmt.Sprintf("%s=%s (%s)", c.Type, c.Status, c.Reason))
					}
				}
			}
		}()
	} else {
		g, err = gocui.NewGui(gocui.Output256)
		if err != nil {
			panic(fmt.Errorf("Error loading gui: %s ", err))
		}
		go func() {
			defer cancel()

			err := ui.CreateTUI(cancel, g, l, conditionChannel)
			if err != nil {
				fmt.Println("CreateTUI error:", err)
			}
		}()
	}

	go func() {
		defer cancel()
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
	}()
	log.Info().Msg("Main", fmt.Sprintf("Warp-server started (mode=%s)!", tunnelMode))
	<-ctxExit.Done()

	log.Info().Msg("Main", "Stopping warp-server...")
	mainLoop.Stop()
	log.Info().Msg("Main", "warp-server stopped")
	time.Sleep(time.Second * 2)
	if g != nil {
		g.Close()
	}

	fmt.Println("Application stopped")
}
