package main

/*
#cgo CFLAGS: -fobjc-arc -Wall
#cgo LDFLAGS: -framework Cocoa -framework IOKit -framework WebKit
#include <stdlib.h>
#include "platform_darwin.h"
*/
import "C"

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

func init() { runtime.LockOSThread() } // macOS allows windows only on the first thread

// ---------------------------------------------------------------------------
// Serial port

type PortInfo struct {
	Name string `json:"name"`
	H4   bool   `json:"h4"` // its USB ID is the NanoVNA's
}

// Real ports are /dev/cu.*; the pseudo terminals the tests use are /dev/ttysNNN.
var reTTY = regexp.MustCompile(`^/dev/(cu\.[A-Za-z0-9._+-]+|ttys\d+)$`)

// listPorts returns the USB serial ports present now, NanoVNAs first.
func listPorts() []PortInfo {
	c := C.ddPorts()
	defer C.free(unsafe.Pointer(c))
	return parsePorts(C.GoString(c))
}

func parsePorts(s string) []PortInfo {
	out := []PortInfo{}
	for _, l := range strings.Split(s, "\n") {
		if f := strings.Split(l, "\t"); len(f) == 3 && reTTY.MatchString(f[0]) {
			out = append(out, PortInfo{f[0], f[1] == "0483" && f[2] == "5740"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].H4 != out[j].H4 {
			return out[i].H4
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// heldBy names another program that has the port open. macOS lets two programs
// share a port, and each then gets half of the other's replies. Every port has
// two names, cu and tty, and either one can be in use.
func heldBy(name string) string {
	for _, n := range []string{name, strings.Replace(name, "/dev/cu.", "/dev/tty.", 1)} {
		p := C.CString(n)
		var who [256]C.char
		held := C.ddHeldBy(p, &who[0], C.int(len(who)))
		C.free(unsafe.Pointer(p))
		if held != 0 {
			return C.GoString(&who[0])
		}
	}
	return ""
}

type ttyPort struct{ fd C.int }

func openSerial(name string) (Port, error) {
	if !reTTY.MatchString(name) {
		return nil, errors.New("pick a USB serial port")
	}
	busy := func(who string) error {
		return fmt.Errorf("%s is in use by %s. Close NanoVNA Saver or anything else using the NanoVNA, then try again", name, who)
	}
	if who := heldBy(name); who != "" {
		return nil, busy(who)
	}
	p := C.CString(name)
	defer C.free(unsafe.Pointer(p))
	var opened C.int
	fd, err := C.ddOpen(p, &opened)
	switch {
	case fd >= 0:
		return &ttyPort{fd}, nil
	case opened != 0:
		return nil, fmt.Errorf("could not set up %s: %w", name, err)
	case errors.Is(err, syscall.EBUSY):
		return nil, busy("another program")
	case errors.Is(err, syscall.ENOENT), errors.Is(err, syscall.ENXIO), errors.Is(err, syscall.ENODEV):
		return nil, fmt.Errorf("%s is gone. Check the USB cable and that the NanoVNA is switched on", name)
	}
	return nil, fmt.Errorf("could not open %s: %w", name, err)
}

func (p *ttyPort) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	n, err := C.ddRead(p.fd, unsafe.Pointer(&b[0]), C.int(len(b)))
	switch {
	case n == -2:
		return 0, errors.New("the port closed")
	case n < 0:
		return 0, err
	}
	return int(n), nil // errno means nothing when the call worked
}

func (p *ttyPort) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	n, err := C.ddWrite(p.fd, unsafe.Pointer(&b[0]), C.int(len(b)))
	switch {
	case n < 0 && errors.Is(err, syscall.ETIMEDOUT):
		return 0, errors.New("write timed out")
	case n < 0:
		return 0, err
	}
	return int(n), nil
}

func (p *ttyPort) Close() error {
	if n, err := C.ddClose(p.fd); n != 0 {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Window and shell

var running *App // for ddQuit

// claim: macOS itself brings up the running copy when the app is opened again.
func claim(_ string, a *App) (string, bool) { running = a; return "", true }
func startURL(a *App) string                { return a.url() }

// runWindow shows the app's window. Closing it or quitting ends the program from
// inside, after ddQuit, so this does not come back.
func runWindow(url, _ string) (opened, closed bool) {
	u := C.CString(url)
	defer C.free(unsafe.Pointer(u))
	C.ddRun(u)
	return true, true
}

//export ddQuit
func ddQuit() {
	if running != nil {
		running.disconnect()
	}
}

func showError(s string) {
	fmt.Fprintln(os.Stderr, s)
	c := C.CString(s)
	defer C.free(unsafe.Pointer(c))
	C.ddAlert(c)
}

func openURL(u string) error    { return exec.Command("/usr/bin/open", u).Run() }
func openFolder(d string) error { return exec.Command("/usr/bin/open", d).Run() }

func documentsDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Documents")
}

const noBrowser = "DipDesk needs a web browser. None could be started."
