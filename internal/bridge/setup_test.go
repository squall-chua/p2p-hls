package bridge_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/stretchr/testify/require"
)

func body(t *testing.T, r *http.Response) string {
	t.Helper()
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	require.NoError(t, err)
	return string(b)
}

func TestSetupMode(t *testing.T) {
	var got bridge.SetupRequest
	b := bridge.New(nil, "secret-token")
	b.SetSetup(func(_ context.Context, r bridge.SetupRequest) error {
		got = r
		if r.Invite == "bad" {
			return errors.New("no such invite")
		}
		return nil
	})
	require.NoError(t, b.Start("127.0.0.1:0"))
	defer b.Close()

	page, err := http.Get(b.BaseURL())
	require.NoError(t, err)
	require.Contains(t, body(t, page), `"setup":true`)

	resp := apiPOST(t, b.BaseURL(), "/api/setup", `{"invite":"bad"}`)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body(t, resp), "no such invite")

	resp = apiPOST(t, b.BaseURL(), "/api/setup", `{"invite":"i","displayName":"n","sharedFolder":"f"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, bridge.SetupRequest{GroupRequest: bridge.GroupRequest{Invite: "i"}, DisplayName: "n", SharedFolder: "f"}, got)

	got = bridge.SetupRequest{}
	anon, err := http.Post(b.BaseURL()+"/api/setup", "application/json", strings.NewReader(`{"invite":"i"}`))
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, anon.StatusCode, "other local pages must not configure the app")
	require.Empty(t, got)

	// The page polls this to learn when the real UI has taken over.
	require.Equal(t, http.StatusNotFound, apiGET(t, b.BaseURL(), "/api/self").StatusCode)
	stream, err := http.Get(b.BaseURL() + "/s/secret-token/n/c/playlist.m3u8")
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, stream.StatusCode)
}

func TestSetupIsGoneOnceConfigured(t *testing.T) {
	_, base := newTestBridge(t, &fakeControl{})
	require.Equal(t, http.StatusNotFound, apiPOST(t, base, "/api/setup", `{}`).StatusCode)
	page, err := http.Get(base)
	require.NoError(t, err)
	require.NotContains(t, body(t, page), `"setup"`)
}

func TestAPIGroup(t *testing.T) {
	c := &fakeControl{}
	_, base := newTestBridge(t, c)
	require.Contains(t, body(t, apiGET(t, base, "/api/status")), `"online":false,"error":"down"`)
	require.JSONEq(t, `{"link":"https://x/join#t","code":"t"}`, body(t, apiPOST(t, base, "/api/invites", "")))
	require.Contains(t, body(t, apiGET(t, base, "/api/members")), `"pendingInvites":2`)
	require.Equal(t, http.StatusNotFound, apiGET(t, base, "/api/invites").StatusCode, "creating an invite must not be a GET")

	require.Equal(t, http.StatusOK, apiPOST(t, base, "/api/members/n5/remove", "").StatusCode)
	require.Equal(t, []string{"n5"}, c.removed)
	require.Equal(t, http.StatusOK, apiPOST(t, base, "/api/invites/cancel", "").StatusCode)
	require.True(t, c.cancelled)
}

func TestAPIPrepareTitle(t *testing.T) {
	_, base := newTestBridge(t, &fakeControl{})
	require.JSONEq(t, `{"contentId":"cid of /v/a.mkv"}`, body(t, apiPOST(t, base, "/api/library/prepare", `{"pendingId":"/v/a.mkv"}`)))
	resp := apiPOST(t, base, "/api/library/prepare", `{"pendingId":"broken"}`)
	require.Equal(t, http.StatusUnprocessableEntity, resp.StatusCode)
	require.Contains(t, body(t, resp), "couldn't be read")
}
