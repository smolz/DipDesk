package main

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// ptySim puts the simulated NanoVNA behind a real macOS terminal device.
// unplug takes it away.
func ptySim(t *testing.T) (name string, unplug func()) {
	t.Helper()
	m, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Skip("no pseudo terminals here")
	}
	var buf [128]byte
	for _, c := range []struct {
		req uintptr
		arg unsafe.Pointer
	}{{syscall.TIOCPTYGRANT, nil}, {syscall.TIOCPTYUNLK, nil}, {syscall.TIOCPTYGNAME, unsafe.Pointer(&buf[0])}} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(m), c.req, uintptr(c.arg)); e != 0 {
			t.Fatal(e)
		}
	}
	if err := syscall.SetNonblock(m, true); err != nil {
		t.Fatal(err)
	}
	s := newSim(false)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		defer syscall.Close(m)
		in, out := make([]byte, 256), make([]byte, 16384)
		for {
			select {
			case <-stop:
				return
			default:
			}
			idle := true
			if n, err := syscall.Read(m, in); err == nil && n > 0 {
				s.Write(in[:n])
				idle = false
			}
			n, err := s.Read(out)
			if err != nil {
				return
			}
			for b := out[:n]; len(b) > 0; {
				w, err := syscall.Write(m, b)
				if err == syscall.EAGAIN {
					time.Sleep(time.Millisecond)
				} else if err != nil {
					return
				} else {
					b = b[w:]
				}
				idle = false
			}
			if idle {
				time.Sleep(time.Millisecond)
			}
		}
	}()
	done := false
	unplug = func() {
		if !done {
			done = true
			close(stop)
			<-stopped
			s.Close()
		}
	}
	t.Cleanup(unplug)
	return string(buf[:bytes.IndexByte(buf[:], 0)]), unplug
}

func TestMacSerial(t *testing.T) {
	name, unplug := ptySim(t)
	p, err := openSerial(name)
	if err != nil {
		t.Fatal(err)
	}
	d, err := openDevice(p, name)
	if err != nil {
		t.Fatal(err)
	}
	if d.Version == "" || d.MaxPoints != 401 {
		t.Errorf("version %q, %d points", d.Version, d.MaxPoints)
	}
	for i := 0; i < 20; i++ { // binary replies hold every byte value, so this catches any translation
		s11, _, err := d.Scan(context.Background(), 1e6, 30e6, 401, 1, false, false, nil)
		if err != nil || len(s11) != 401 {
			t.Fatalf("sweep %d: %d points, %v", i, len(s11), err)
		}
	}
	unplug()
	if _, _, err := d.Scan(context.Background(), 1e6, 30e6, 401, 1, false, false, nil); err == nil {
		t.Error("an unplugged NanoVNA went unnoticed")
	}
	if _, err := openSerial("/etc/passwd"); err == nil {
		t.Error("opened something that is not a serial port")
	}
	if _, err := openSerial("/dev/cu.usbmodem99999"); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("missing port: %v", err)
	}
}

func TestMacPortInUse(t *testing.T) {
	name, _ := ptySim(t)
	c := exec.Command("/bin/sh", "-c", "exec sleep 30 <"+name)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait() }()
	who := ""
	for i := 0; i < 100 && who != "sleep"; i++ {
		time.Sleep(20 * time.Millisecond)
		who = heldBy(name)
	}
	if who != "sleep" {
		t.Fatalf("held by %q", who)
	}
	if _, err := openSerial(name); err == nil || !strings.Contains(err.Error(), "in use by sleep") {
		t.Errorf("a port in use: %v", err)
	}
}

func TestMacPorts(t *testing.T) {
	got := fmt.Sprint(parsePorts("/dev/cu.usbserial-3110\t1a86\t7523\n/dev/cu.usbmodem4001\t0483\t5740\n/dev/cu.usbmodem1\t0483\ta34c\n"))
	if want := "[{/dev/cu.usbmodem4001 true} {/dev/cu.usbmodem1 false} {/dev/cu.usbserial-3110 false}]"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	t.Log("on this Mac:", listPorts())
}
