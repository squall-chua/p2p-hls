package bridge_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/squall-chua/p2p-hls/internal/bridge"
	"github.com/stretchr/testify/require"
)

type fakeShell struct {
	folders []string
	quit    bool
	shown   bool
	calls   []string
}

func (f *fakeShell) Run() int64 { return 7 }
func (f *fakeShell) Folders() bridge.FoldersView {
	return bridge.FoldersView{Folders: f.folders, CanShare: true}
}
func (f *fakeShell) SetFolders(folders []string) error {
	if len(folders) == 0 {
		return errors.New("why not")
	}
	f.folders = folders
	return nil
}
func (f *fakeShell) ListFolders(path string) (bridge.FolderListing, error) {
	return bridge.FolderListing{Path: path}, nil
}
func (f *fakeShell) Update() bridge.UpdateView { return bridge.UpdateView{} }
func (f *fakeShell) InstallUpdate() bool       { return false }
func (f *fakeShell) Quit()                     { f.quit = true }
func (f *fakeShell) Show()                     { f.shown = true }
func (f *fakeShell) Groups() ([]bridge.GroupView, error) {
	return []bridge.GroupView{{ID: "wss://x/ws", Name: "Film club", Current: true}}, nil
}
func (f *fakeShell) JoinGroup(_ context.Context, req bridge.GroupRequest) error {
	f.calls = append(f.calls, "join "+req.Invite+req.OwnerKey+req.GroupName)
	return nil
}
func (f *fakeShell) SwitchGroup(id string) error {
	f.calls = append(f.calls, "switch "+id)
	return nil
}
func (f *fakeShell) ForgetGroup(string) error { return errors.New("not that one") }

func TestShellRoutes(t *testing.T) {
	s := &fakeShell{folders: []string{"/a"}}
	b, base := newTestBridge(t, &fakeControl{})
	b.SetShell(s)
	require.JSONEq(t, `{"run":7}`, body(t, apiGET(t, base, "/api/run")))
	require.JSONEq(t, `{"folders":["/a"],"canShare":true}`, body(t, apiGET(t, base, "/api/folders")))
	require.Contains(t, body(t, apiGET(t, base, "/api/browse?path=%2Fa%20b")), `"path":"/a b"`)

	require.Equal(t, http.StatusOK, apiPOST(t, base, "/api/folders", `{"folders":["/b"]}`).StatusCode)
	require.Equal(t, []string{"/b"}, s.folders)
	resp := apiPOST(t, base, "/api/folders", `{"folders":[]}`)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body(t, resp), "why not")

	require.JSONEq(t, `[{"id":"wss://x/ws","name":"Film club","current":true}]`, body(t, apiGET(t, base, "/api/groups")))
	require.Equal(t, http.StatusOK, apiPOST(t, base, "/api/groups/join", `{"invite":"i","ownerKey":"k","groupName":"n"}`).StatusCode)
	require.Equal(t, http.StatusOK, apiPOST(t, base, "/api/groups/switch", `{"id":"wss://y/ws"}`).StatusCode)
	require.Equal(t, []string{"join ikn", "switch wss://y/ws"}, s.calls)
	require.Contains(t, body(t, apiPOST(t, base, "/api/groups/forget", `{"id":"z"}`)), "not that one")
	require.Equal(t, http.StatusBadRequest, apiPOST(t, base, "/api/groups/join", `nonsense`).StatusCode)
	require.Equal(t, http.StatusOK, apiPOST(t, base, "/api/show", "").StatusCode)
	require.True(t, s.shown)

	anon, err := http.Post(base+"/api/quit", "", nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, anon.StatusCode, "other pages must not close the app")
	require.False(t, s.quit)
	require.Equal(t, http.StatusOK, apiPOST(t, base, "/api/quit", "").StatusCode)
	require.True(t, s.quit)
}
