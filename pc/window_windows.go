//go:build windows

package main

import (
	"log"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
)

// ClipBridge's own window: a native Windows window with the page inside it,
// using the WebView2 engine that ships with Windows 10/11. It belongs to
// ClipBridge.exe, so the taskbar shows and pins it as ClipBridge.

var (
	pIsIconic                 = user32.NewProc("IsIconic")
	pShowWindow               = user32.NewProc("ShowWindow")
	pAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
	pSetCurrentProcessAUMID   = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	pSystemParametersInfo     = user32.NewProc("SystemParametersInfoW")
	pSetWindowPos             = user32.NewProc("SetWindowPos")

	winMu   sync.Mutex
	winHWND uintptr
	winOpen bool
)

func init() {
	p, _ := syscall.UTF16PtrFromString("ClipBridge.ClipBridge")
	pSetCurrentProcessAUMID.Call(uintptr(unsafe.Pointer(p)))
}

func openWindow(url string) {
	winMu.Lock()
	if winOpen {
		h := winHWND
		winMu.Unlock()
		if h != 0 {
			if r, _, _ := pIsIconic.Call(h); r != 0 {
				pShowWindow.Call(h, 9) // SW_RESTORE
			}
			pShowWindow.Call(h, 5) // SW_SHOW
			pSetForegroundWindow.Call(h)
		}
		return
	}
	winOpen = true
	winMu.Unlock()

	go func() {
		runtime.LockOSThread() // the window and its message loop live on this thread
		defer func() {
			winMu.Lock()
			winOpen, winHWND = false, 0
			winMu.Unlock()
		}()
		w := webview2.NewWithOptions(webview2.WebViewOptions{
			DataPath:  filepath.Join(dataDir(), "webview"),
			AutoFocus: true,
			WindowOptions: webview2.WindowOptions{
				Title:  "ClipBridge",
				Width:  960,
				Height: 640,
				IconId: 1, // the icon embedded in ClipBridge.exe
			},
		})
		if w == nil {
			log.Printf("Built-in window unavailable (WebView2 runtime missing?); using the browser")
			openBrowser(url)
			return
		}
		winMu.Lock()
		winHWND = uintptr(w.Window())
		winMu.Unlock()
		w.SetSize(480, 420, webview2.HintMin)
		placeWindow(winHWND)
		w.Navigate(url)
		w.Run() // returns when the window is closed; ClipBridge keeps running in the tray
	}()
}

// placeWindow sizes the window to the screen's work area (its size when
// restored) and then maximizes it, so it always opens fully on screen.
func placeWindow(h uintptr) {
	var r struct{ L, T, R, B int32 }
	if ok, _, _ := pSystemParametersInfo.Call(0x30, 0, uintptr(unsafe.Pointer(&r)), 0); ok != 0 { // SPI_GETWORKAREA
		w, ht := r.R-r.L, r.B-r.T
		rw, rh := w*4/5, ht*17/20
		pSetWindowPos.Call(h, 0, uintptr(r.L+(w-rw)/2), uintptr(r.T+(ht-rh)/2), uintptr(rw), uintptr(rh),
			0x0004|0x0010) // SWP_NOZORDER | SWP_NOACTIVATE
	}
	pShowWindow.Call(h, 3) // SW_MAXIMIZE
}

// allowForeground lets the running ClipBridge bring its window to the front
// when a second copy is started (Windows otherwise blocks that).
func allowForeground() { pAllowSetForegroundWindow.Call(0xFFFFFFFF) }
