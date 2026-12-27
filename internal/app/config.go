// Package app wires Nodes together and loads configuration.
package app

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

// Config is the Node's settings, loaded from config.toml.
type Config struct {
	DisplayName  string `toml:"display_name"`
	SignalingURL string `toml:"signaling_url"`
	// SignalingToken is the access token, if the signaling server requires one.
	SignalingToken string `toml:"signaling_token"`
	// AllowInsecureSignaling permits ws:// to a non-loopback server.
	AllowInsecureSignaling bool `toml:"allow_insecure_signaling"`

	// Groups are all those the User has joined; SignalingURL is the current one.
	Groups []Group `toml:"groups"`

	STUNServers       []string     `toml:"stun_servers"`
	TURNServers       []TURNServer `toml:"turn_servers"`
	SharedFolders     []string     `toml:"shared_folders"`
	DefaultVisibility string       `toml:"default_visibility"` // "restricted" | "public"
	AllowList         []string     `toml:"allow_list"`
	BlockList         []string     `toml:"block_list"`
	DataDir           string       `toml:"data_dir"`
	CacheMaxGB        float64      `toml:"cache_max_gb"`
	CheckUpdates      bool         `toml:"check_updates"` // asks GitHub once a day
}

// TURNServer is a relay for peers that can't connect directly.
type TURNServer struct {
	URL        string `toml:"url"` // e.g. "turn:turn.example.com:3478"
	Username   string `toml:"username"`
	Credential string `toml:"credential"`
}

// checkSignalingURL refuses to reach a remote signaling server in the clear,
// which would expose the access token and everyone's presence.
func (c Config) checkSignalingURL() error {
	u, err := url.Parse(c.SignalingURL)
	if err != nil {
		return fmt.Errorf("signaling_url: %w", err)
	}
	switch u.Scheme {
	case "wss":
		return nil
	case "ws":
		ip := net.ParseIP(u.Hostname())
		if c.AllowInsecureSignaling || u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
		return fmt.Errorf("signaling_url %q is unencrypted; use wss://, or set allow_insecure_signaling = true on a trusted network", c.SignalingURL)
	}
	return fmt.Errorf("signaling_url %q must start with wss:// or ws://", c.SignalingURL)
}

func defaults() Config {
	return Config{
		DisplayName:       "anonymous",
		SignalingURL:      "ws://localhost:8080/ws",
		STUNServers:       []string{"stun:stun.l.google.com:19302"},
		DefaultVisibility: "restricted",
		CacheMaxGB:        2,
		CheckUpdates:      true,
	}
}

// LoadConfig reads path over the defaults. A missing file yields pure defaults.
func LoadConfig(path string) (Config, error) {
	cfg := defaults()
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return Config{}, err
	}
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return Config{}, err
	}
	switch cfg.DefaultVisibility {
	case "public", "restricted":
	default:
		return Config{}, fmt.Errorf(`default_visibility must be "public" or "restricted", not %q`, cfg.DefaultVisibility)
	}
	if cfg.CacheMaxGB <= 0 {
		return Config{}, fmt.Errorf("cache_max_gb must be positive")
	}
	return cfg, nil
}

// ConfigDir returns the per-user config directory for the app.
func ConfigDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "p2p-hls"), nil
}
