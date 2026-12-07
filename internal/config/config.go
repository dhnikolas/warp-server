package config

import (
	"fmt"
	"os"
	"time"

	"github.com/go-playground/validator/v10"
	yaml "gopkg.in/yaml.v2"
)

const tunnelCheckTimeoutEnv = "WARP_TUNNEL_CHECK_TIMEOUT"

type Config struct {
	TunnelCheckTimeout time.Duration `yaml:"-"`
	CiscoHost          string        `validate:"required" yaml:"cisco_host"`
	CiscoUsername      string        `validate:"required" yaml:"cisco_username"`
	CiscoPassword      string        `validate:"required" yaml:"cisco_password"`
	LocalUsername      string        `validate:"required" yaml:"local_username"`
	LocalPassword      string        `validate:"required" yaml:"local_password"`
	LocalHost          string        `validate:"required" yaml:"localhost"`
	TunnelAddress      string        `validate:"required" yaml:"tunnel_address"`
}

func LoadConfig() (*Config, error) {
	homedir, _ := os.UserHomeDir()
	file, err := os.ReadFile(homedir + "/" + ".warp-server.yaml")
	if err != nil {
		return nil, err
	}

	cfg := &Config{TunnelCheckTimeout: 90 * time.Second}

	if err := yaml.Unmarshal(file, &cfg); err != nil {
		return nil, err
	}
	if raw, ok := os.LookupEnv(tunnelCheckTimeoutEnv); ok {
		timeout, err := time.ParseDuration(raw)
		if err != nil || timeout <= 0 {
			return nil, fmt.Errorf("%s must be a positive duration (e.g. 90s or 2m)", tunnelCheckTimeoutEnv)
		}
		cfg.TunnelCheckTimeout = timeout
	}

	validate := validator.New()
	err = validate.Struct(cfg)
	if err != nil {
		return nil, err
	}

	return cfg, nil
}
