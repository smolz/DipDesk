package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func signed(t *testing.T, priv ed25519.PrivateKey, u update) []byte {
	t.Helper()
	p, _ := json.Marshal(u)
	b, err := json.Marshal(map[string][]byte{"payload": p, "sig": ed25519.Sign(priv, p)})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeApp makes a small signed app that is DipDesk in name only.
func fakeApp(t *testing.T, folder string, build int) string {
	t.Helper()
	app := filepath.Join(folder, "DipDesk.app")
	os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755)
	os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleExecutable</key><string>DipDesk</string><key>CFBundleIdentifier</key><string>%s</string><key>CFBundleVersion</key><string>%d</string></dict></plist>`, bundleID, build)), 0o644)
	exe, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(app, "Contents", "MacOS", "DipDesk"), exe, 0o755)
	if b, err := exec.Command("codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return app
}

func TestUpdateSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	key := base64.StdEncoding.EncodeToString(pub)
	u := update{Version: "9.9.9", Build: 99, MinOS: "13.0", URL: "https://example.com/a.zip", Size: 10, SHA256: strings.Repeat("a", 64)}
	good := signed(t, priv, u)
	if got, err := parseUpdate(good, key); err != nil || got != u {
		t.Errorf("a good file: %+v, %v", got, err)
	}
	var s map[string][]byte
	json.Unmarshal(good, &s)
	s["payload"] = []byte(strings.Replace(string(s["payload"]), "example.com", "example.org", 1))
	changed, _ := json.Marshal(s)
	for name, c := range map[string]struct {
		b   []byte
		key string
	}{"another key": {signed(t, other, u), key}, "changed": {changed, key}, "not JSON": {[]byte("<html>"), key}, "empty": {nil, key},
		"no key in the app": {good, ""}, "incomplete": {signed(t, priv, update{Build: 99}), key}} {
		if _, err := parseUpdate(c.b, c.key); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestUpdateInstall(t *testing.T) {
	src, dir := t.TempDir(), t.TempDir()
	zip := filepath.Join(src, "a.zip")
	if err := exec.Command("ditto", "-c", "-k", "--keepParent", fakeApp(t, src, 20), zip).Run(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(zip)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/a.zip" {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	sum := sha256.Sum256(b)
	good := update{Version: "9.9.9", Build: 20, MinOS: "13.0", URL: srv.URL + "/a.zip", Size: int64(len(b)), SHA256: hex.EncodeToString(sum[:])}
	app := fakeApp(t, dir, 19)
	for name, change := range map[string]func(*update){
		"wrong sum":   func(u *update) { u.SHA256 = strings.Repeat("0", 64) },
		"too large":   func(u *update) { u.Size-- },
		"missing":     func(u *update) { u.URL = srv.URL + "/b.zip" },
		"wrong build": func(u *update) { u.Build = 21 },
	} {
		u := good
		change(&u)
		if err := installUpdate(u, app); err == nil {
			t.Errorf("%s: installed", name)
		}
		if got := plistValue(app, "CFBundleVersion"); got != "19" {
			t.Fatalf("%s: the old app was touched, build %q", name, got)
		}
	}
	if err := installUpdate(good, app); err != nil {
		t.Fatal(err)
	}
	if got := plistValue(app, "CFBundleVersion"); got != "20" {
		t.Errorf("build %q after the update", got)
	}
	if e, _ := os.ReadDir(dir); len(e) != 1 {
		t.Errorf("left behind: %v", e)
	}
}

func TestAtLeast(t *testing.T) {
	for _, c := range []struct {
		have, want string
		ok         bool
	}{{"27.4", "13.0", true}, {"13.0", "13.0", true}, {"13", "13.0", true}, {"12.7.6", "13.0", false}, {"13.1", "13.2", false}, {"14.0", "13.5", true}} {
		if atLeast(c.have, c.want) != c.ok {
			t.Errorf("%s at least %s: %v", c.have, c.want, !c.ok)
		}
	}
}
