package bridge

import (
	"context"
	"encoding/json"
	"net/http"
)

// Shell is the program around the Node: its settings and its lifetime. Unlike
// Control it is there during first run too.
type Shell interface {
	// Run differs every time the Node (re)starts, so the UI can tell when it has.
	Run() int64
	Folders() FoldersView
	// SetFolders saves the Shared folders and restarts the Node to apply them.
	SetFolders(folders []string) error
	ListFolders(path string) (FolderListing, error)
	Groups() ([]GroupView, error)
	// JoinGroup joins or starts a group and restarts the Node in it.
	JoinGroup(ctx context.Context, req GroupRequest) error
	SwitchGroup(id string) error
	ForgetGroup(id string) error
	// Show brings the UI to the front.
	Show()
	Quit()
	Update() UpdateView
	// InstallUpdate restarts the program as the new version, if that is ready.
	InstallUpdate() bool
}

// UpdateView is a newer version of the program; Version is empty if there is none.
type UpdateView struct {
	Version string `json:"version"`
	Ready   bool   `json:"ready"` // downloaded; otherwise the User has to get it from Notes
	Notes   string `json:"notes"`
	Watched bool   `json:"watched"` // someone is watching from us, which a restart stops
}

// GroupView is a group the User has joined.
type GroupView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Current bool   `json:"current"`
}

// FoldersView is what this Node shares.
type FoldersView struct {
	Folders  []string `json:"folders"`
	CanShare bool     `json:"canShare"` // false if ffmpeg is missing
}

// FolderListing is one level of the disk, for choosing a folder.
type FolderListing struct {
	Path    string        `json:"path"`
	Folders []FolderEntry `json:"folders"`
	Trail   []FolderEntry `json:"trail"`            // from the top of the disk to Path
	Videos  int           `json:"videos"`           // directly in Path
	Places  []FolderEntry `json:"places,omitempty"` // where to start; only with the first listing
}
type FolderEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// SetShell installs the program's own controls.
func (b *Bridge) SetShell(s Shell) {
	b.mu.Lock()
	b.shell = s
	b.mu.Unlock()
}

// handleShell serves the Shell's routes and reports whether path was one.
func handleShell(w http.ResponseWriter, r *http.Request, path string, s Shell) bool {
	switch r.Method + " " + path {
	case "GET run":
		writeJSON(w, map[string]int64{"run": s.Run()})
	case "GET folders":
		writeJSON(w, s.Folders())
	case "POST folders":
		type body struct {
			Folders []string `json:"folders"`
		}
		handleChange(w, r, func(b body) error { return s.SetFolders(b.Folders) })
	case "GET groups":
		groups, err := s.Groups()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return true
		}
		writeJSON(w, groups)
	case "POST groups/join":
		handleChange(w, r, func(req GroupRequest) error { return s.JoinGroup(r.Context(), req) })
	case "POST groups/switch":
		handleChange(w, r, func(g GroupView) error { return s.SwitchGroup(g.ID) })
	case "POST groups/forget":
		handleChange(w, r, func(g GroupView) error { return s.ForgetGroup(g.ID) })
	case "GET browse":
		list, err := s.ListFolders(r.URL.Query().Get("path"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return true
		}
		writeJSON(w, list)
	case "POST show":
		w.WriteHeader(http.StatusOK)
		s.Show()
	case "POST quit":
		w.WriteHeader(http.StatusOK)
		s.Quit()
	case "GET update":
		writeJSON(w, s.Update())
	case "POST update":
		if !s.InstallUpdate() {
			http.Error(w, "the update isn't ready", http.StatusConflict)
			return true
		}
		w.WriteHeader(http.StatusOK)
	default:
		return false
	}
	return true
}

// handleChange passes a request's body to apply, whose error is shown to the User.
func handleChange[T any](w http.ResponseWriter, r *http.Request, apply func(T) error) {
	var body T
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := apply(body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
}
