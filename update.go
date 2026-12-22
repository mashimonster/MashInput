package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Set at build time by the release workflow: -X main.version=v1.2.3
// A local build.bat build stays "dev" and never offers updates.
var version = "dev"

const repo = "mashimonster/MashInput"

type Update struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	Newer   bool   `json:"newer"`
	Notes   string `json:"notes"`
	Err     string `json:"err"`
	exeURL  string
	sumURL  string
}

var (
	updMu   sync.Mutex
	updInfo = Update{Current: version}
)

// versionNewer reports whether tag a (like v1.10.0) is newer than b.
func versionNewer(a, b string) bool {
	pa, pb := verParts(a), verParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func verParts(v string) [3]int {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	for i, s := range strings.SplitN(v, ".", 3) {
		n, _ := strconv.Atoi(strings.TrimFunc(s, func(r rune) bool { return r < '0' || r > '9' }))
		out[i] = n
	}
	return out
}

func trustedURL(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" {
		return false
	}
	return u.Host == "github.com" || strings.HasSuffix(u.Host, ".githubusercontent.com")
}

func checkUpdate() {
	if version == "dev" {
		setUpd(Update{Current: version, Err: "Dev build: updates are off (use the exe from Releases)"})
		return
	}
	c := &http.Client{Timeout: 15 * time.Second}
	req, _ := http.NewRequest("GET", "https://api.github.com/repos/"+repo+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Symput")
	res, err := c.Do(req)
	u := Update{Current: version}
	if err != nil {
		u.Err = "Could not check for updates"
		setUpd(u)
		return
	}
	defer res.Body.Close()
	var rel struct {
		Tag    string `json:"tag_name"`
		Body   string `json:"body"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&rel) != nil {
		u.Err = "Could not check for updates"
		setUpd(u)
		return
	}
	u.Latest, u.Notes = rel.Tag, rel.Body
	if len(u.Notes) > 600 {
		u.Notes = u.Notes[:600]
	}
	// Releases ship the same program under two names: Symput.exe, and MashInput.exe
	// so that installs from before the rename can still update.
	for _, a := range rel.Assets {
		switch a.Name {
		case "Symput.exe":
			u.exeURL = a.URL
		case "Symput.exe.sha256":
			u.sumURL = a.URL
		}
	}
	if u.exeURL == "" || u.sumURL == "" {
		for _, a := range rel.Assets {
			switch a.Name {
			case "MashInput.exe":
				u.exeURL = a.URL
			case "MashInput.exe.sha256":
				u.sumURL = a.URL
			}
		}
	}
	u.Newer = versionNewer(rel.Tag, version) && trustedURL(u.exeURL) && trustedURL(u.sumURL)
	setUpd(u)
}

func setUpd(u Update) { updMu.Lock(); updInfo = u; updMu.Unlock() }

func updateLoop() {
	cleanOld()
	for {
		checkUpdate()
		time.Sleep(30 * time.Minute)
	}
}

func cleanOld() {
	if exe, err := os.Executable(); err == nil {
		go func() {
			for i := 0; i < 10; i++ { // the old copy may still be closing
				if os.Remove(exe+".old") == nil || !fileExists(exe+".old") {
					return
				}
				time.Sleep(time.Second)
			}
		}()
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func fetch(u string, limit int64) ([]byte, error) {
	c := &http.Client{Timeout: 3 * time.Minute}
	res, err := c.Get(u)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("download failed (%d)", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("file too large")
	}
	return b, err
}

// applyUpdate downloads the new exe, checks its SHA-256, swaps it in for the
// running one and starts it. Windows lets a running exe be renamed.
func applyUpdate() error {
	updMu.Lock()
	u := updInfo
	updMu.Unlock()
	if !u.Newer {
		return errors.New("no update available")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	sumTxt, err := fetch(u.sumURL, 4096)
	if err != nil {
		return err
	}
	want := strings.ToLower(strings.Fields(string(sumTxt) + " ")[0])
	data, err := fetch(u.exeURL, 64<<20)
	if err != nil {
		return err
	}
	got := sha256.Sum256(data)
	if hex.EncodeToString(got[:]) != want {
		return errors.New("download did not match its checksum, update cancelled")
	}
	if len(data) < 1<<20 || data[0] != 'M' || data[1] != 'Z' {
		return errors.New("downloaded file is not a program")
	}
	nw := exe + ".new"
	if err := os.WriteFile(nw, data, 0o755); err != nil {
		return err
	}
	os.Remove(exe + ".old")
	if err := os.Rename(exe, exe+".old"); err != nil {
		os.Remove(nw)
		return err
	}
	if err := os.Rename(nw, exe); err != nil {
		os.Rename(exe+".old", exe)
		return err
	}
	if err := exec.Command(exe, "--restarted").Start(); err != nil {
		return err
	}
	go func() { time.Sleep(300 * time.Millisecond); os.Exit(0) }()
	return nil
}

func updateRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/api/update", func(w http.ResponseWriter, r *http.Request) {
		updMu.Lock()
		u := updInfo
		updMu.Unlock()
		json.NewEncoder(w).Encode(u)
	})
	mux.HandleFunc("/api/update/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-MashInput") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		checkUpdate()
		updMu.Lock()
		u := updInfo
		updMu.Unlock()
		json.NewEncoder(w).Encode(u)
	})
	mux.HandleFunc("/api/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("X-MashInput") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if err := applyUpdate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Write([]byte("ok"))
	})
}
