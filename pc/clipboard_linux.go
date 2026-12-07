//go:build linux

// Linux clipboard through the standard command-line helpers:
// wl-clipboard (wl-copy / wl-paste) on Wayland, xclip on X11.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

type linuxBackend int

const (
	backendNone linuxBackend = iota
	backendWayland
	backendX11
)

var (
	clipBackend linuxBackend
	clipCounter atomic.Uint32
)

func have(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func clipInit() error {
	wayland := os.Getenv("WAYLAND_DISPLAY") != ""
	x11 := os.Getenv("DISPLAY") != "" // also set under Wayland when XWayland is available
	switch {
	case wayland && have("wl-paste") && have("wl-copy") && waylandCanWatch():
		clipBackend = backendWayland
	case x11 && have("xclip"):
		// X11, or a Wayland desktop such as GNOME that doesn't let apps watch
		// the clipboard: XWayland mirrors the clipboard, and xclip can watch that.
		clipBackend = backendX11
	case wayland:
		return errors.New("ClipBridge needs xclip (or wl-clipboard on KDE, Sway and other wlroots desktops).\n\nInstall it with your package manager, for example:\n  sudo apt install xclip wl-clipboard\n  sudo dnf install xclip wl-clipboard\n  sudo pacman -S xclip wl-clipboard")
	case x11:
		return errors.New("ClipBridge needs xclip.\n\nInstall it with your package manager, for example:\n  sudo apt install xclip\n  sudo dnf install xclip\n  sudo pacman -S xclip")
	default:
		return errors.New("no graphical session found (neither WAYLAND_DISPLAY nor DISPLAY is set)")
	}
	log.Printf("Clipboard: using %s", map[linuxBackend]string{backendWayland: "wl-clipboard (Wayland)", backendX11: "xclip (X11)"}[clipBackend])
	if clipBackend == backendWayland {
		go watchWayland()
	} else {
		go watchX11()
	}
	return nil
}

// waylandCanWatch checks that the compositor supports clipboard watching
// (the data-control protocol: KDE, Sway, Hyprland and other wlroots
// desktops). Without it, wl-paste --watch exits straight away.
func waylandCanWatch() bool {
	cmd := exec.Command("wl-paste", "--watch", "true")
	if cmd.Start() != nil {
		return false
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
		return false
	case <-time.After(800 * time.Millisecond):
		_ = cmd.Process.Kill()
		<-done
		return true
	}
}

// watchWayland bumps the counter every time the clipboard changes, using
// wl-paste's own change notifications (no polling).
func watchWayland() {
	for {
		cmd := exec.Command("wl-paste", "--watch", "echo", "changed")
		out, err := cmd.StdoutPipe()
		if err == nil && cmd.Start() == nil {
			sc := bufio.NewScanner(out)
			for sc.Scan() {
				clipCounter.Add(1)
			}
			_ = cmd.Wait()
		}
		time.Sleep(2 * time.Second) // compositor restarted, or wl-paste missing; try again
	}
}

// watchX11 polls the clipboard owner's timestamp, which changes on every
// copy and is cheap to read. Apps that don't offer it are compared by content.
func watchX11() {
	var last string
	for {
		time.Sleep(400 * time.Millisecond)
		key := ""
		if ts, err := xclipOut("TIMESTAMP"); err == nil && len(ts) > 0 && len(ts) < 64 {
			key = "t" + string(ts)
		} else {
			targets := x11Targets()
			switch {
			case targets["image/png"]:
				if b, err := xclipOut("image/png"); err == nil {
					key = fmt.Sprintf("i%x", sha256.Sum256(b))
				}
			default:
				if b, err := xclipOut("UTF8_STRING"); err == nil {
					key = fmt.Sprintf("s%x", sha256.Sum256(b))
				}
			}
		}
		if key != last {
			last = key
			clipCounter.Add(1)
		}
	}
}

func clipSeq() uint32 { return clipCounter.Load() }

func run(stdin []byte, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg != "" {
			return nil, fmt.Errorf("%s: %s", name, msg)
		}
		return nil, err
	}
	return out.Bytes(), nil
}

func xclipOut(target string) ([]byte, error) {
	return run(nil, "xclip", "-selection", "clipboard", "-t", target, "-o")
}

func x11Targets() map[string]bool {
	m := map[string]bool{}
	b, err := xclipOut("TARGETS")
	if err != nil {
		return m
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			m[l] = true
		}
	}
	return m
}

func waylandTypes() map[string]bool {
	m := map[string]bool{}
	b, err := run(nil, "wl-paste", "--list-types")
	if err != nil {
		return m
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			m[l] = true
		}
	}
	return m
}

// private reports whether the copying app (KeePassXC, Bitwarden and other
// password managers) asked clipboard managers to leave this copy alone.
func private(types map[string]bool, read func(string) ([]byte, error)) bool {
	if types["x-kde-passwordManagerHint"] {
		if b, err := read("x-kde-passwordManagerHint"); err == nil && strings.TrimSpace(string(b)) == "secret" {
			return true
		}
	}
	return types["ExcludeClipboardContentFromMonitorProcessing"]
}

var textTypes = []string{"text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "STRING", "TEXT"}

func clipRead() (string, []byte, error) {
	var types map[string]bool
	var read func(string) ([]byte, error)
	switch clipBackend {
	case backendWayland:
		types = waylandTypes()
		read = func(t string) ([]byte, error) { return run(nil, "wl-paste", "--no-newline", "--type", t) }
	case backendX11:
		types = x11Targets()
		read = xclipOut
	default:
		return "", nil, errEmpty
	}
	if len(types) == 0 {
		return "", nil, errEmpty
	}
	if private(types, read) {
		return "", nil, errSkip
	}
	if types["image/png"] {
		if b, err := read("image/png"); err == nil && len(b) > 0 {
			return "image/png", b, nil
		}
	}
	for _, t := range textTypes {
		if types[t] {
			b, err := read(t)
			if err != nil {
				return "", nil, err
			}
			if len(b) == 0 {
				return "", nil, errEmpty
			}
			return "text/plain", b, nil
		}
	}
	// Images offered only as JPEG, BMP and so on are skipped; apps that copy
	// images almost always offer PNG too.
	return "", nil, errEmpty
}

// setOwner hands the data to wl-copy or xclip, which fork into the
// background and keep serving the clipboard until something else is copied.
// Their stderr must not be a pipe: the forked copy would hold it open.
func setOwner(stdin []byte, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%s failed: %v", name, err)
		}
	case <-time.After(3 * time.Second):
	}
	return nil
}

func clipWriteText(s string) error {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	switch clipBackend {
	case backendWayland:
		return setOwner([]byte(s), "wl-copy", "--type", "text/plain;charset=utf-8")
	case backendX11:
		return setOwner([]byte(s), "xclip", "-selection", "clipboard", "-t", "UTF8_STRING", "-i")
	}
	return errors.New("no clipboard")
}

func clipWriteImage(png []byte, _ image.Image) error {
	switch clipBackend {
	case backendWayland:
		return setOwner(png, "wl-copy", "--type", "image/png")
	case backendX11:
		return setOwner(png, "xclip", "-selection", "clipboard", "-t", "image/png", "-i")
	}
	return errors.New("no clipboard")
}
