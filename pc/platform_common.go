package main

// trayActions are what the tray icon's menu can do.
type trayActions struct {
	url    string // the window's address
	open   func()
	pause  func() bool // toggles pause, returns new state
	paused func() bool
	quit   func()
}
