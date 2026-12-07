//go:build !windows && !linux

package main

import (
	"errors"
	"fmt"
	"log"
	"os"
)

func openWindow(url string) { fmt.Println("Open", url) }

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}

func runTray(trayActions) {}

func trayRemove() {}

func trayNotify(title, text string) { log.Printf("notify: %s: %s", title, text) }

func startupSupported() bool { return false }

func startupEnabled() bool { return false }

func setStartup(bool) error { return errors.New("only available on Windows") }

func allowForeground() {}
