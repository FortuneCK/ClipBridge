//go:build linux

package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"fyne.io/systray"
	"github.com/godbus/dbus/v5"
)

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	log.Print(msg)
	if !gtkMessage(msg) {
		notify("ClipBridge", msg)
	}
	os.Exit(1)
}

func allowForeground() {}

// ---------- tray (StatusNotifierItem over D-Bus: KDE, Cinnamon, XFCE, and
// GNOME with the AppIndicator extension) ----------

var trayEnd func()

func runTray(acts trayActions) {
	start, end := systray.RunWithExternalLoop(func() {
		systray.SetIcon(iconPNG)
		systray.SetTitle("ClipBridge")
		systray.SetTooltip("ClipBridge")
		mOpen := systray.AddMenuItem("Open ClipBridge", "Show the ClipBridge window")
		mPause := systray.AddMenuItem(pauseLabel(acts.paused()), "Stop or restart syncing")
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("Quit", "Quit ClipBridge")
		systray.SetOnTapped(acts.open) // left click on the icon
		go func() {
			for {
				select {
				case <-mOpen.ClickedCh:
					acts.open()
				case <-mPause.ClickedCh:
					mPause.SetTitle(pauseLabel(acts.pause()))
				case <-mQuit.ClickedCh:
					acts.quit()
				}
			}
		}()
	}, nil)
	trayEnd = end
	start()
	runGTK(acts.url) // blocks on the main thread while there's a display
}

func pauseLabel(paused bool) string {
	if paused {
		return "Resume syncing"
	}
	return "Pause syncing"
}

func trayRemove() {
	if trayEnd != nil {
		trayEnd()
	}
	gtkQuit()
}

// ---------- notifications ----------

var (
	busOnce sync.Once
	sessBus *dbus.Conn
)

func sessionBus() *dbus.Conn {
	busOnce.Do(func() {
		c, err := dbus.ConnectSessionBus()
		if err != nil {
			log.Printf("No D-Bus session: %v", err)
			return
		}
		sessBus = c
	})
	return sessBus
}

func notify(title, text string) {
	c := sessionBus()
	if c == nil {
		return
	}
	obj := c.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	icon := filepath.Join(dataDir(), "icon.png")
	call := obj.Call("org.freedesktop.Notifications.Notify", 0,
		"ClipBridge", uint32(0), icon, title, text, []string{},
		map[string]dbus.Variant{"desktop-entry": dbus.MakeVariant("clipbridge")}, int32(5000))
	if call.Err != nil {
		log.Printf("notification failed: %v", call.Err)
	}
}

func trayNotify(title, text string) { notify(title, text) }

// ---------- start on login (XDG autostart) ----------

func autostartFile() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "autostart", "clipbridge.desktop")
}

func startupSupported() bool { return true }

func startupEnabled() bool {
	_, err := os.Stat(autostartFile())
	return err == nil
}

func exePath() string {
	if p := os.Getenv("APPIMAGE"); p != "" { // running from an AppImage
		return p
	}
	p, err := os.Executable()
	if err != nil {
		return "clipbridge"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

func desktopQuote(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\$`") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\\\`, `"`, `\"`, "`", "\\`", "$", `\$`)
	return `"` + r.Replace(s) + `"`
}

func setStartup(on bool) error {
	f := autostartFile()
	if !on {
		err := os.Remove(f)
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	entry := "[Desktop Entry]\nType=Application\nName=ClipBridge\nComment=Clipboard sync between your PC and phone\n" +
		"Exec=" + desktopQuote(exePath()) + " --background\nIcon=" + writeIcon() + "\nTerminal=false\n" +
		"X-GNOME-Autostart-enabled=true\n"
	return os.WriteFile(f, []byte(entry), 0o644)
}
