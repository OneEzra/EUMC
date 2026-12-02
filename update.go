package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// In-app updates. The app asks GitHub for the newest release of the public repository,
// and on request downloads its Windows zip, checks the zip's SHA-256 against the one GitHub
// publishes for that file, swaps the .exe in place and restarts. Nothing about this PC or
// the church is sent; it is a plain read of public release information.

const (
	updateRepo    = "OneEzra/EUMC"
	updateMaxSize = 100 << 20 // refuse anything bigger than this
	// How often a running app looks on its own (it also looks each time it starts).
	// Releases are expected to be rare; the Settings button checks on demand.
	updateEvery = 7 * 24 * time.Hour
	exeName     = "VideoSecurityLookup.exe"
)

type updateInfo struct {
	Current    string `json:"current"`
	Latest     string `json:"latest,omitempty"`
	Available  bool   `json:"available"`
	Notes      string `json:"notes,omitempty"`
	Page       string `json:"page,omitempty"` // release page on GitHub
	Published  string `json:"published,omitempty"`
	CanInstall bool   `json:"canInstall"` // only the Windows app replaces itself
	Checked    int64  `json:"checked,omitempty"`
	Error      string `json:"error,omitempty"`

	assetURL, assetName, digest, sumsURL string
}

var (
	updMu   sync.Mutex
	updLast updateInfo
	updBusy bool
)

type ghAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"` // "sha256:…" (GitHub adds this for release files)
}
type ghRelease struct {
	Tag        string    `json:"tag_name"`
	Name       string    `json:"name"`
	Body       string    `json:"body"`
	Draft      bool      `json:"draft"`
	HTMLURL    string    `json:"html_url"`
	Published  time.Time `json:"published_at"`
	Assets     []ghAsset `json:"assets"`
	Prerelease bool      `json:"prerelease"`
}

// parseVersion turns "v0.2.0" or "0.2.0" into numbers; ok is false if it isn't a version.
func parseVersion(v string) (out [3]int, ok bool) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+ "); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func newerVersion(a, b string) bool { // is a newer than b?
	va, ok1 := parseVersion(a)
	vb, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := range va {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

var updClient = &http.Client{Timeout: 5 * time.Minute}

func ghGet(ctx context.Context, u string) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "VideoSecurityLookup/"+version)
	res, err := updClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, fmt.Errorf("GitHub answered %s", res.Status)
	}
	return res, nil
}

// checkUpdate looks for a newer release: at start-up, then at most once every 7 days unless force.
func checkUpdate(ctx context.Context, force bool) updateInfo {
	updMu.Lock()
	if !force && updLast.Checked > 0 && time.Since(time.UnixMilli(updLast.Checked)) < updateEvery {
		info := updLast
		updMu.Unlock()
		return info
	}
	updMu.Unlock()

	info := updateInfo{Current: version, CanInstall: runtime.GOOS == "windows", Checked: time.Now().UnixMilli()}
	res, err := ghGet(ctx, "https://api.github.com/repos/"+updateRepo+"/releases?per_page=10")
	if err != nil {
		info.Error = "Couldn't check for updates: " + err.Error()
	} else {
		var rels []ghRelease
		err = json.NewDecoder(io.LimitReader(res.Body, 5<<20)).Decode(&rels)
		res.Body.Close()
		if err != nil {
			info.Error = "Couldn't read the update information"
		}
		// newest release (by version number) that has the Windows zip
		for _, r := range rels {
			if r.Draft {
				continue
			}
			want := "VideoSecurityLookup-" + r.Tag + "-windows.zip"
			for _, a := range r.Assets {
				if a.Name == want && (info.Latest == "" || newerVersion(r.Tag, info.Latest)) {
					info.Latest, info.Notes, info.Page = r.Tag, strings.TrimSpace(r.Body), r.HTMLURL
					info.Published = r.Published.Format("Jan 2, 2006")
					info.assetURL, info.assetName, info.digest = a.URL, a.Name, a.Digest
					info.sumsURL = ""
					for _, s := range r.Assets {
						if strings.EqualFold(s.Name, "SHA256SUMS.txt") {
							info.sumsURL = s.URL
						}
					}
				}
			}
		}
		info.Available = info.Latest != "" && newerVersion(info.Latest, version)
	}
	updMu.Lock()
	updLast = info
	updMu.Unlock()
	return info
}

// allowedDownload keeps downloads to GitHub's own hosts.
func allowedDownload(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "github.com" || strings.HasSuffix(h, ".githubusercontent.com")
}

func download(ctx context.Context, u string, limit int64) ([]byte, error) {
	if !allowedDownload(u) {
		return nil, errors.New("the download address isn't on GitHub")
	}
	res, err := ghGet(ctx, u)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("the download is larger than expected")
	}
	return b, nil
}

// expectedSHA256 is the zip's published SHA-256: from GitHub's own digest for the file,
// or else from a SHA256SUMS.txt attached to the release. No published hash, no install.
func expectedSHA256(ctx context.Context, info updateInfo) (string, error) {
	if h, ok := strings.CutPrefix(strings.ToLower(info.digest), "sha256:"); ok && len(h) == 64 {
		return h, nil
	}
	if info.sumsURL != "" {
		b, err := download(ctx, info.sumsURL, 64<<10)
		if err != nil {
			return "", err
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) == 2 && strings.TrimPrefix(f[1], "*") == info.assetName && len(f[0]) == 64 {
				return strings.ToLower(f[0]), nil
			}
		}
	}
	return "", errors.New("the release has no published checksum, so it won't be installed automatically")
}

// installUpdate downloads, verifies and swaps in the new .exe, then starts it.
// The caller exits this process once the response has gone out.
func (a *App) installUpdate(ctx context.Context) error {
	if runtime.GOOS != "windows" {
		return errors.New("updates install on the Windows camera PC")
	}
	if a.exportRunning() {
		return errors.New("an export is still running; update when it has finished")
	}
	updMu.Lock()
	if updBusy {
		updMu.Unlock()
		return errors.New("an update is already in progress")
	}
	updBusy = true
	updMu.Unlock()
	defer func() { updMu.Lock(); updBusy = false; updMu.Unlock() }()

	info := checkUpdate(ctx, true)
	if !info.Available {
		if info.Error != "" {
			return errors.New(info.Error)
		}
		return errors.New("this is already the newest version")
	}
	want, err := expectedSHA256(ctx, info)
	if err != nil {
		return err
	}
	zipBytes, err := download(ctx, info.assetURL, updateMaxSize)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	sum := sha256.Sum256(zipBytes)
	if hex.EncodeToString(sum[:]) != want {
		return errors.New("the download didn't match its published checksum, so it was not installed")
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return errors.New("the download isn't a valid zip")
	}
	var newExe []byte
	for _, f := range zr.File {
		if strings.EqualFold(filepath.Base(f.Name), exeName) && f.UncompressedSize64 < updateMaxSize {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			newExe, err = io.ReadAll(io.LimitReader(rc, updateMaxSize))
			rc.Close()
			if err != nil {
				return err
			}
		}
	}
	if len(newExe) < 1<<20 || !bytes.HasPrefix(newExe, []byte("MZ")) {
		return errors.New("the zip doesn't contain the app")
	}

	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	// A running .exe can't be overwritten on Windows, but it can be renamed.
	tmp := exe + ".new"
	old := strings.TrimSuffix(exe, filepath.Ext(exe)) + ".old.exe"
	if err := os.WriteFile(tmp, newExe, 0o755); err != nil {
		return fmt.Errorf("couldn't write next to the app (%v). If the app is in Program Files, move it to a folder like Documents, or download the update by hand", err)
	}
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("couldn't replace the app file: %v", err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		_ = os.Rename(old, exe) // put the old one back
		os.Remove(tmp)
		return fmt.Errorf("couldn't replace the app file: %v", err)
	}
	args := append(append([]string{}, os.Args[1:]...), "-after-update")
	if err := startDetached(exe, args); err != nil {
		_ = os.Rename(exe, tmp) // roll back so the PC still has a working app
		_ = os.Rename(old, exe)
		return fmt.Errorf("couldn't start the new version: %v", err)
	}
	return nil
}

func (a *App) exportRunning() bool {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	for _, j := range a.jobs {
		if !j.snapshot().Done {
			return true
		}
	}
	return false
}

// removeOldExe deletes the copy left behind by the last update (best effort).
func removeOldExe() {
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(strings.TrimSuffix(exe, filepath.Ext(exe)) + ".old.exe")
	}
}
