package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
)

const maxDisplayName = 64 // the signaling server cuts longer ones

// An invite is https://<signaling host>/join#<token>. The token is a one-time code,
// the server's owner key, or a token the whole group shares, depending on the
// server; it is sent the same way. It is in the fragment so that opening the link
// doesn't send it anywhere.
const (
	invitePath    = "/join"
	signalingPath = "/ws"
)

// ParseInvite returns the signaling URL and access token an invite link or code
// stands for.
func ParseInvite(invite string) (signalingURL, token string, err error) {
	bad := errors.New("that doesn't look like an invite; paste the whole code or link you were sent")
	invite = strings.TrimSpace(invite)
	if m := inviteCode.FindStringSubmatch(invite); m != nil {
		invite = groupURL(m[1]) + invitePath + "#" + m[2]
	}
	u, err := url.Parse(invite)
	if err != nil || u.Host == "" || u.User != nil {
		return "", "", bad
	}
	base, ok := strings.CutSuffix(strings.TrimSuffix(u.Path, "/"), invitePath)
	if !ok {
		return "", "", bad
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", "", bad
	}
	token = u.Fragment
	signalingURL = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: base + signalingPath}).String()
	if (Config{SignalingURL: signalingURL}).checkSignalingURL() != nil {
		return "", "", errors.New("that invite isn't secure; it should start with https://")
	}
	return signalingURL, token, nil
}

// inviteURL is the inverse of ParseInvite. It returns "" if the address can't be
// expressed as an invite.
func (c Config) inviteURL(token string) string {
	u, err := url.Parse(c.SignalingURL)
	if err != nil {
		return ""
	}
	base, ok := strings.CutSuffix(u.Path, signalingPath)
	if !ok {
		return ""
	}
	scheme := map[string]string{"wss": "https", "ws": "http"}[u.Scheme]
	invite := (&url.URL{Scheme: scheme, Host: u.Host, Path: base + invitePath, Fragment: token}).String()
	if _, _, err := ParseInvite(invite); err != nil {
		return ""
	}
	return invite
}

// Setup checks the answers from the first-run screen, including that the User really
// gets into the group, and writes them to a new config file. Its errors are shown to
// the User. It never overwrites an existing file.
func Setup(ctx context.Context, id *identity.Identity, configPath string, req bridge.SetupRequest) error {
	name, err := cleanName(req.DisplayName)
	if err != nil {
		return err
	}
	out := struct {
		DisplayName    string   `toml:"display_name"`
		SignalingURL   string   `toml:"signaling_url"`
		SignalingToken string   `toml:"signaling_token,omitempty"`
		SharedFolders  []string `toml:"shared_folders,omitempty"`
		Groups         []Group  `toml:"groups"`
	}{DisplayName: name}
	if strings.TrimSpace(req.SharedFolder) != "" {
		dir, err := cleanFolder(req.SharedFolder)
		if err != nil {
			return err
		}
		out.SharedFolders = []string{dir}
	}
	g, err := EnterGroup(ctx, id, name, req.GroupRequest)
	if err != nil {
		return err
	}
	out.SignalingURL, out.SignalingToken, out.Groups = g.SignalingURL, g.SignalingToken, []Group{g}
	raw, err := toml.Marshal(out)
	if err != nil {
		return err
	}
	return writeNew(configPath, raw)
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxDisplayName {
		return "", fmt.Errorf("enter a name of up to %d characters", maxDisplayName)
	}
	return name, nil
}

func cleanFolder(dir string) (string, error) {
	dir = strings.Trim(strings.TrimSpace(dir), `"`) // Windows' "Copy as path" adds quotes
	if rest, ok := strings.CutPrefix(dir, "~"); ok && (rest == "" || os.IsPathSeparator(rest[0])) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("enter the full path of the folder, starting from the top")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("there is no folder at %s", dir)
	}
	return filepath.Clean(dir), nil
}

// writeNew creates path with private permissions (it holds the access token) and
// fails if it already exists.
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path) // half a file would stop setup from running again
	}
	return err
}
