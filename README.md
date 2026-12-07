## Install warp-server
```ssh
brew install dhnikolas/tools/warp-server
```

### Configuration
#### Create file ~/.warp-server.yaml
```yaml
cisco_host: 'profile_name' #Vpn profile name
cisco_username: 'john.doe'
cisco_password: '*****'
local_username: 'john'
local_password: '****'
localhost: '127.0.0.1' #Always this local address
tunnel_address: '192.168.64.8:8080' #Virtual Machine IP
```

The TCP tunnel health check times out after 90 seconds by default. Set
`WARP_TUNNEL_CHECK_TIMEOUT` to a positive duration when starting the server, for example:

```sh
WARP_TUNNEL_CHECK_TIMEOUT=2m warp-server
```

### Tunnel Modes & Flags

By default, `warp-server` runs a built-in multi-goroutine SOCKS5 server (`go-socks5`) instead of single-threaded `ssh -D`.

- `--ssh-tunnel` — switch back to the legacy OpenSSH (`ssh -D`) tunnel mechanism.
- `--headless` — run without TUI and write logs to stdout (enabled automatically when stdout is not a TTY).

