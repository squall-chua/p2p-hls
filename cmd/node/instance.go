package main

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

// claimInstance makes this the running program for a config dir by creating path,
// which later holds the UI's address. If another one is already running it returns
// that one's address instead: two programs with one identity would fight over it.
func claimInstance(path, nodeID string) (url string, err error) {
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return "", f.Close()
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		if url := findInstance(path, nodeID); url != "" {
			return url, nil
		}
		// Left behind by a crash or a power cut.
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
}

// findInstance returns the address in path if our UI answers there. It allows a
// moment for a program that is just starting or restarting.
func findInstance(path, nodeID string) string {
	client := http.Client{Timeout: time.Second}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		raw, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return "" // it was just quitting
		}
		if err != nil || !strings.HasPrefix(string(raw), "http://127.0.0.1:") {
			continue
		}
		resp, err := client.Get(string(raw))
		if err != nil {
			continue
		}
		page, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if strings.Contains(string(page), nodeID) { // not some other program on that port
			return string(raw)
		}
	}
	return ""
}

var bootstrapJSON = regexp.MustCompile(`__P2P__=(\{.*?\})</script>`)

// showInstance asks the program at url to bring its UI to the front.
func showInstance(url string) {
	letOthersTakeFocus()
	if err := askToShow(url); err != nil {
		_ = openBrowser(url)
	}
}

func askToShow(url string) error {
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if err != nil {
		return err
	}
	var boot struct{ Token string }
	m := bootstrapJSON.FindSubmatch(page)
	if m == nil {
		return errors.New("not our page")
	}
	if err := json.Unmarshal(m[1], &boot); err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, url+"/api/show", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+boot.Token)
	if resp, err = client.Do(req); err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return nil
}
