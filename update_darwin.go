package main

// Updating the Mac app. A small signed file on the releases page names the
// newest build. Only a file signed with the matching private key is believed,
// and only a download with the size and SHA-256 it gives is installed.

/*
#include <stdlib.h>
#include "platform_darwin.h"
*/
import "C"

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const bundleID = "io.github.myqrplife.dipdesk"

var ( // the tests and test builds change these
	updateURL = "https://github.com/smolz/DipDesk/releases/latest/download/mac-update.json"
	updateKey = "5L6P+Kf0isXgs0AhP1C8i8yyWQNTaMKGzBR+56MZQ88=" // public half, base64
)

type update struct {
	Version string `json:"version"` // DipDesk's own version
	Build   int    `json:"build"`   // goes up with every Mac build
	MinOS   string `json:"minOS"`
	URL     string `json:"url"` // the zipped app
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

// parseUpdate checks the signature before it looks at anything else.
func parseUpdate(b []byte, key string) (u update, err error) {
	var s struct{ Payload, Sig []byte }
	pub, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return u, errors.New("this copy has no update key")
	}
	if json.Unmarshal(b, &s) != nil || !ed25519.Verify(pub, s.Payload, s.Sig) {
		return u, errors.New("the update information is not signed with DipDesk's key")
	}
	if json.Unmarshal(s.Payload, &u) != nil || u.Build <= 0 || u.URL == "" || u.Size <= 0 || len(u.SHA256) != 64 {
		return u, errors.New("the update information is incomplete")
	}
	return u, nil
}

// fetch copies an address to w and fails if there is more than max bytes.
func fetch(url string, max int64, limit time.Duration, w io.Writer) error {
	resp, err := (&http.Client{Timeout: limit}).Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answered %s", resp.Status)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, max+1))
	if err == nil && n > max {
		err = errors.New("the download is larger than it should be")
	}
	return err
}

func latestUpdate() (update, error) {
	var b strings.Builder
	if err := fetch(updateURL, 64<<10, 20*time.Second, &b); err != nil {
		return update{}, err
	}
	return parseUpdate([]byte(b.String()), updateKey)
}

// thisApp finds the app this program runs from.
func thisApp() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	switch {
	case filepath.Ext(app) != ".app":
		return "", errors.New("only the DipDesk app can update itself")
	case strings.Contains(app, "/AppTranslocation/"): // macOS runs a fresh download from a read-only copy
		return "", errors.New("move DipDesk to the Applications folder, then open it from there")
	}
	return app, nil
}

func plistValue(app, key string) string {
	b, _ := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-o", "-", filepath.Join(app, "Contents", "Info.plist")).Output()
	return strings.TrimSpace(string(b))
}

// installUpdate downloads and checks the new app, then swaps it with the old one.
// If anything goes wrong the old one stays in place.
func installUpdate(u update, app string) error {
	folder := filepath.Dir(app)
	left, _ := filepath.Glob(filepath.Join(folder, ".dipdesk-update-*")) // from an update that was cut short
	for _, d := range left {
		os.RemoveAll(d)
	}
	tmp, err := os.MkdirTemp(folder, ".dipdesk-update-") // same disk, so the swap is a rename
	if err != nil {
		return fmt.Errorf("this account can't change %s", folder)
	}
	defer os.RemoveAll(tmp)
	zip := filepath.Join(tmp, "update.zip")
	f, err := os.Create(zip)
	if err != nil {
		return err
	}
	sum := sha256.New()
	err = fetch(u.URL, u.Size, 15*time.Minute, io.MultiWriter(f, sum))
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return fmt.Errorf("the download failed: %w", err)
	}
	if hex.EncodeToString(sum.Sum(nil)) != strings.ToLower(u.SHA256) {
		return errors.New("the download is damaged or is not the right file")
	}
	fresh := filepath.Join(tmp, "new", "DipDesk.app")
	if exec.Command("/usr/bin/ditto", "-x", "-k", zip, filepath.Dir(fresh)).Run() != nil {
		return errors.New("the download could not be unpacked")
	}
	if exec.Command("/usr/bin/codesign", "--verify", "--strict", fresh).Run() != nil ||
		plistValue(fresh, "CFBundleIdentifier") != bundleID || plistValue(fresh, "CFBundleVersion") != strconv.Itoa(u.Build) {
		return errors.New("the download is not the DipDesk app it should be")
	}
	old := filepath.Join(tmp, "old.app")
	if err = os.Rename(app, old); err != nil {
		return fmt.Errorf("macOS did not allow the app to be replaced: %w", err)
	}
	if err = os.Rename(fresh, app); err != nil {
		if e := os.Rename(old, app); e != nil { // keep the old app where it can be found
			os.Rename(old, filepath.Join(folder, "DipDesk old.app"))
		}
		return fmt.Errorf("the new app could not be put in place: %w", err)
	}
	return nil
}

// atLeast compares versions such as 13.0 and 27.4.
func atLeast(have, want string) bool {
	a, b := strings.Split(have, "."), strings.Split(want, ".")
	for i := range b {
		w, _ := strconv.Atoi(b[i])
		h := 0
		if i < len(a) {
			h, _ = strconv.Atoi(a[i])
		}
		if h != w {
			return h > w
		}
	}
	return true
}

// ask shows a message and says whether its first button was chosen.
func ask(title, text, yes, no string) bool {
	var c [4]*C.char
	for i, s := range []string{title, text, yes, no} {
		c[i] = C.CString(s)
		defer C.free(unsafe.Pointer(c[i]))
	}
	return C.ddAsk(c[0], c[1], c[2], c[3]) != 0
}

func windowTitle(s string) {
	c := C.CString(s)
	defer C.free(unsafe.Pointer(c))
	C.ddTitle(c)
}

var updating sync.Mutex // one check at a time

//export ddUpdate
func ddUpdate(manual C.int) { go updateFlow(manual != 0) }

// updateFlow runs away from the first thread. Checks that nobody asked for keep
// quiet unless there is something to install.
func updateFlow(manual bool) {
	if !updating.TryLock() {
		return
	}
	defer updating.Unlock()
	say := func(title, text string) {
		if manual {
			ask(title, text, "OK", "")
		}
	}
	app, err := thisApp()
	if err != nil {
		say("DipDesk can't update itself", "To do that, "+err.Error()+".")
		return
	}
	u, err := latestUpdate()
	if err != nil {
		say("Could not check for updates", err.Error()+".")
		return
	}
	C.ddUpdateChecked()
	build := int(C.ddBuild())
	if u.Build <= build {
		say("DipDesk is up to date", fmt.Sprintf("You have version %s (build %d), the newest there is.", appVersion, build))
		return
	}
	if v, _ := syscall.Sysctl("kern.osproductversion"); !atLeast(v, u.MinOS) {
		say("There is a newer DipDesk, but not for this Mac", fmt.Sprintf("Version %s needs macOS %s or later.", u.Version, u.MinOS))
		return
	}
	if !ask("There is a newer DipDesk", fmt.Sprintf("Version %s (build %d) is ready. You have version %s (build %d).\n\nDipDesk will close, put in the new version and open again. Your calibrations and saved results are kept.",
		u.Version, u.Build, appVersion, build), "Install and Reopen", "Later") {
		return
	}
	windowTitle("DipDesk: downloading the update…")
	err = installUpdate(u, app)
	windowTitle("DipDesk")
	if err != nil {
		ask("The update was not installed", "Reason: "+err.Error()+". You still have the version you had.", "OK", "")
		return
	}
	// Wait for this copy to finish, which puts the NanoVNA's settings back, then open the new one
	exec.Command("/bin/sh", "-c", `while kill -0 "$1" 2>/dev/null; do sleep 0.2; done; exec /usr/bin/open "$2"`, "sh", strconv.Itoa(os.Getpid()), app).Start()
	C.ddTerminate()
}
