package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/squall-chua/p2p-hls/internal/identity"
	"github.com/squall-chua/p2p-hls/internal/signaling"
)

// Group is one the User has joined. The Node is in one at a time: the one whose
// address is in Config.SignalingURL.
type Group struct {
	Name           string `toml:"name"` // "" if it has none
	SignalingURL   string `toml:"signaling_url"`
	SignalingToken string `toml:"signaling_token,omitempty"`
}

// defaultServer is where invite codes and new groups live. worker/src/join.ts names
// it too. P2P_HLS_SERVER replaces it, for tests and for other people's servers.
const defaultServer = "https://p2p-hls-signaling.squallchua.workers.dev"

// inviteCode is what is left of an invite link once the server is known. The group
// is missing for a server's first group.
var (
	inviteCode = regexp.MustCompile(`^(?:([a-z0-9]{10})-)?([0-9A-Za-z]{16,64})$`)
	groupPath  = regexp.MustCompile(`^(?:/g/([a-z0-9]{10}))?` + invitePath + `$`)
)

func server() string {
	if s := os.Getenv("P2P_HLS_SERVER"); s != "" {
		return strings.TrimSuffix(s, "/")
	}
	return defaultServer
}

// groupURL is the base address of a group on our server.
func groupURL(group string) string {
	if group == "" {
		return server()
	}
	return server() + "/g/" + group
}

// codeFor shortens an invite link to a code, or returns "" if it is for a server
// the other person's app wouldn't know.
func codeFor(link string) string {
	rest, ok := strings.CutPrefix(link, server())
	path, secret, _ := strings.Cut(rest, "#")
	m := groupPath.FindStringSubmatch(path)
	if !ok || m == nil {
		return ""
	}
	code := secret
	if m[1] != "" {
		code = m[1] + "-" + secret
	}
	if !inviteCode.MatchString(code) {
		return ""
	}
	return code
}

// EnterGroup joins the group req is an invite to, or starts a new one if it has the
// owner key. Its errors are shown to the User.
func EnterGroup(ctx context.Context, id *identity.Identity, displayName string, req bridge.GroupRequest) (Group, error) {
	starting := req.OwnerKey != ""
	var g Group
	token := strings.TrimSpace(req.OwnerKey)
	if starting {
		var err error
		if g.Name, err = cleanName(req.GroupName); err != nil {
			return Group{}, errors.New("give the group a name")
		}
		link := groupURL(strings.ToLower(rand.Text()[:10])) + invitePath
		if g.SignalingURL, _, err = ParseInvite(link); err != nil {
			return Group{}, err
		}
	} else {
		var err error
		if g.SignalingURL, token, err = ParseInvite(req.Invite); err != nil {
			return Group{}, err
		}
	}

	client, err := signaling.Dial(ctx, g.SignalingURL, id, displayName, token)
	switch {
	case starting && errors.Is(err, signaling.ErrNotMember):
		return Group{}, errors.New("that isn't the server's owner key")
	case errors.Is(err, signaling.ErrBadToken):
		return Group{}, errors.New("the server refused this invite; it may be incomplete or out of date, so ask for a new one")
	case errors.Is(err, signaling.ErrNotMember):
		return Group{}, errors.New("this invite has already been used or has expired; ask for a new one")
	case errors.Is(err, signaling.ErrNoSuchGroup):
		return Group{}, errors.New("the server doesn't support groups yet; whoever runs it needs to update it")
	case err != nil:
		return Group{}, fmt.Errorf("couldn't connect to the server: %w", err)
	}
	defer client.Close()
	if starting {
		if err := client.SetGroupName(ctx, g.Name); err != nil {
			return Group{}, err
		}
	} else {
		g.Name = client.Group()
	}
	if client.Role() == "" { // otherwise the server knows us now; don't leave a key lying around
		g.SignalingToken = token
	}
	return g, nil
}

// JoinedGroups lists the User's groups, including a current one that was only ever
// written as signaling_url.
func (c Config) JoinedGroups() []Group {
	if slices.ContainsFunc(c.Groups, func(g Group) bool { return g.SignalingURL == c.SignalingURL }) {
		return c.Groups
	}
	return append([]Group{{SignalingURL: c.SignalingURL, SignalingToken: c.SignalingToken}}, c.Groups...)
}

// Label is the group's name, or failing that its server's.
func (g Group) Label() string {
	if g.Name != "" {
		return g.Name
	}
	if u, err := url.Parse(g.SignalingURL); err == nil && u.Host != "" {
		return u.Host
	}
	return g.SignalingURL
}

// AddGroup saves g, replacing an older entry for the same group, and makes it the
// current one.
func AddGroup(configPath string, g Group) error {
	return editGroups(configPath, func(groups []Group) ([]Group, Group, error) {
		if i := indexGroup(groups, g.SignalingURL); i >= 0 {
			groups[i] = g
		} else {
			groups = append(groups, g)
		}
		return groups, g, nil
	})
}

// SwitchGroup makes a group the User joined before the current one.
func SwitchGroup(configPath, signalingURL string) error {
	return editGroups(configPath, func(groups []Group) ([]Group, Group, error) {
		i := indexGroup(groups, signalingURL)
		if i < 0 {
			return nil, Group{}, errors.New("you haven't joined that group")
		}
		return groups, groups[i], nil
	})
}

// ForgetGroup drops a group from the list. It can't be the current one.
func ForgetGroup(configPath, signalingURL string) error {
	cfg, err := LoadConfig(configPath)
	if err != nil {
		return err
	}
	if signalingURL == cfg.SignalingURL {
		return errors.New("switch to another group first")
	}
	return editGroups(configPath, func(groups []Group) ([]Group, Group, error) {
		current := groups[indexGroup(groups, cfg.SignalingURL)]
		return slices.DeleteFunc(groups, func(g Group) bool { return g.SignalingURL == signalingURL }), current, nil
	})
}

func indexGroup(groups []Group, signalingURL string) int {
	return slices.IndexFunc(groups, func(g Group) bool { return g.SignalingURL == signalingURL })
}

// editGroups saves the list and the current group that edit returns.
func editGroups(configPath string, edit func([]Group) ([]Group, Group, error)) error {
	cfg, err := LoadConfig(configPath)
	if err != nil {
		return err
	}
	groups, current, err := edit(cfg.JoinedGroups())
	if err != nil {
		return err
	}
	return editConfig(configPath, func(settings map[string]any) {
		settings["groups"] = groups
		settings["signaling_url"] = current.SignalingURL
		settings["signaling_token"] = current.SignalingToken
	})
}
