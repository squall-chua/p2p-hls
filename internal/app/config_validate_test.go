package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSignalingURLMustBeEncryptedUnlessLocal(t *testing.T) {
	for url, ok := range map[string]bool{
		"wss://signal.example.com/ws": true, "ws://localhost:8080/ws": true, "ws://127.0.0.1:1/ws": true, "ws://[::1]:1/ws": true,
		"ws://signal.example.com/ws": false, "ws://192.168.1.5/ws": false, "ws://localhost.evil.com/ws": false, "https://x/ws": false,
	} {
		require.Equal(t, ok, Config{SignalingURL: url}.checkSignalingURL() == nil, url)
	}
	require.NoError(t, Config{SignalingURL: "ws://192.168.1.5/ws", AllowInsecureSignaling: true}.checkSignalingURL())
}

func TestLoadConfigTURNAndValidation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	require.NoError(t, os.WriteFile(p, []byte("[[turn_servers]]\nurl = \"turn:t:3478\"\nusername = \"u\"\ncredential = \"c\"\n"), 0o600))
	cfg, err := LoadConfig(p)
	require.NoError(t, err)
	require.Equal(t, []TURNServer{{URL: "turn:t:3478", Username: "u", Credential: "c"}}, cfg.TURNServers)
	require.NoError(t, os.WriteFile(p, []byte(`default_visibility = "pubic"`), 0o600))
	_, err = LoadConfig(p)
	require.ErrorContains(t, err, "default_visibility")
}
