//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	shell32  = syscall.NewLazyDLL("shell32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	pShellNotifyIcon       = shell32.NewProc("Shell_NotifyIconW")
	pGetModuleHandle       = kernel32.NewProc("GetModuleHandleW")
	pRegisterClassEx       = user32.NewProc("RegisterClassExW")
	pCreateWindowEx        = user32.NewProc("CreateWindowExW")
	pDefWindowProc         = user32.NewProc("DefWindowProcW")
	pGetMessage            = user32.NewProc("GetMessageW")
	pTranslateMessage      = user32.NewProc("TranslateMessage")
	pDispatchMessage       = user32.NewProc("DispatchMessageW")
	pPostMessage           = user32.NewProc("PostMessageW")
	pRegisterWindowMessage = user32.NewProc("RegisterWindowMessageW")
	pLoadImage             = user32.NewProc("LoadImageW")
	pLoadIcon              = user32.NewProc("LoadIconW")
	pGetSystemMetrics      = user32.NewProc("GetSystemMetrics")
	pCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	pAppendMenu            = user32.NewProc("AppendMenuW")
	pSetMenuDefaultItem    = user32.NewProc("SetMenuDefaultItem")
	pTrackPopupMenu        = user32.NewProc("TrackPopupMenu")
	pDestroyMenu           = user32.NewProc("DestroyMenu")
	pSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	pGetCursorPos          = user32.NewProc("GetCursorPos")
	pMessageBox            = user32.NewProc("MessageBoxW")

	pRegCreateKeyEx  = advapi32.NewProc("RegCreateKeyExW")
	pRegSetValueEx   = advapi32.NewProc("RegSetValueExW")
	pRegQueryValueEx = advapi32.NewProc("RegQueryValueExW")
	pRegDeleteValue  = advapi32.NewProc("RegDeleteValueW")
	pRegCloseKey     = advapi32.NewProc("RegCloseKey")
)

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func copyU16(dst []uint16, s string) {
	u, _ := syscall.UTF16FromString(s)
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}

// ---------- window, errors ----------

// openBrowser is the fallback when the built-in window can't be created
// (the WebView2 runtime is missing): show the page in the default browser.
func openBrowser(url string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}

func fatal(msg string) {
	pMessageBox.Call(0, uintptr(unsafe.Pointer(u16(msg))), uintptr(unsafe.Pointer(u16("ClipBridge"))), 0x10)
	os.Exit(1)
}

// ---------- start with Windows (HKCU Run key) ----------

const (
	hkcu    = ^uintptr(0x7FFFFFFE) // HKEY_CURRENT_USER, sign-extended
	runKey  = `Software\Microsoft\Windows\CurrentVersion\Run`
	valName = "ClipBridge"
)

func openRunKey() (uintptr, error) {
	var k uintptr
	r, _, _ := pRegCreateKeyEx.Call(hkcu, uintptr(unsafe.Pointer(u16(runKey))), 0, 0, 0,
		0x0002|0x0001, 0, uintptr(unsafe.Pointer(&k)), 0) // KEY_SET_VALUE|KEY_QUERY_VALUE
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return k, nil
}

func startupSupported() bool { return true }

func startupEnabled() bool {
	k, err := openRunKey()
	if err != nil {
		return false
	}
	defer pRegCloseKey.Call(k)
	var size uint32
	r, _, _ := pRegQueryValueEx.Call(k, uintptr(unsafe.Pointer(u16(valName))), 0, 0, 0, uintptr(unsafe.Pointer(&size)))
	return r == 0
}

func setStartup(on bool) error {
	k, err := openRunKey()
	if err != nil {
		return err
	}
	defer pRegCloseKey.Call(k)
	if !on {
		r, _, _ := pRegDeleteValue.Call(k, uintptr(unsafe.Pointer(u16(valName))))
		if r != 0 && r != 2 { // 2 = not found
			return syscall.Errno(r)
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	val, _ := syscall.UTF16FromString(`"` + exe + `" -background`)
	r, _, _ := pRegSetValueEx.Call(k, uintptr(unsafe.Pointer(u16(valName))), 0, 1, // REG_SZ
		uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

// ---------- tray icon ----------

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type msgT struct {
	HWnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	PtX, PtY int32
	LPrivate uint32
}

const (
	trayMsg         = 0x8001 // WM_APP + 1
	nifMessage      = 0x01
	nifIcon         = 0x02
	nifTip          = 0x04
	nifInfo         = 0x10
	nifShowTip      = 0x80
	nimAdd          = 0
	nimModify       = 1
	nimDelete       = 2
	nimSetVersion   = 4
	ninSelect       = 0x400
	ninKeySelect    = 0x401
	ninBalloonClick = 0x405
	wmContextMenu   = 0x7B
	menuOpen        = 1
	menuPause       = 2
	menuQuit        = 3
)

var tray struct {
	mu             sync.Mutex
	ok             bool
	hwnd           uintptr
	nid            notifyIconData
	bigIcon        uintptr
	taskbarCreated uintptr
	acts           trayActions
}

func trayAdd() {
	tray.nid.UFlags = nifMessage | nifIcon | nifTip | nifShowTip
	pShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&tray.nid)))
	tray.nid.UVersion = 4
	pShellNotifyIcon.Call(nimSetVersion, uintptr(unsafe.Pointer(&tray.nid)))
}

func setTip(s string) {
	tray.mu.Lock()
	defer tray.mu.Unlock()
	if !tray.ok {
		return
	}
	tray.nid.SzTip = [128]uint16{}
	copyU16(tray.nid.SzTip[:], s)
	tray.nid.UFlags = nifTip | nifShowTip
	pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&tray.nid)))
}

func tipText() string {
	if tray.acts.paused != nil && tray.acts.paused() {
		return "ClipBridge (paused)"
	}
	return "ClipBridge"
}

func trayNotify(title, text string) {
	tray.mu.Lock()
	defer tray.mu.Unlock()
	if !tray.ok {
		return
	}
	tray.nid.SzInfo = [256]uint16{}
	tray.nid.SzInfoTitle = [64]uint16{}
	copyU16(tray.nid.SzInfo[:], text)
	copyU16(tray.nid.SzInfoTitle[:], title)
	tray.nid.UFlags = nifInfo
	tray.nid.DwInfoFlags = 0x04 | 0x20 // NIIF_USER | NIIF_LARGE_ICON
	tray.nid.HBalloonIcon = tray.bigIcon
	pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&tray.nid)))
}

func trayRemove() {
	tray.mu.Lock()
	defer tray.mu.Unlock()
	if tray.ok {
		pShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&tray.nid)))
		tray.ok = false
	}
}

func showMenu(hwnd uintptr, x, y int32) {
	m, _, _ := pCreatePopupMenu.Call()
	if m == 0 {
		return
	}
	defer pDestroyMenu.Call(m)
	pauseLabel := "Pause syncing"
	if tray.acts.paused() {
		pauseLabel = "Resume syncing"
	}
	pAppendMenu.Call(m, 0, menuOpen, uintptr(unsafe.Pointer(u16("Open ClipBridge"))))
	pAppendMenu.Call(m, 0, menuPause, uintptr(unsafe.Pointer(u16(pauseLabel))))
	pAppendMenu.Call(m, 0x800, 0, 0) // separator
	pAppendMenu.Call(m, 0, menuQuit, uintptr(unsafe.Pointer(u16("Quit ClipBridge"))))
	pSetMenuDefaultItem.Call(m, menuOpen, 0)
	pSetForegroundWindow.Call(hwnd)
	cmd, _, _ := pTrackPopupMenu.Call(m, 0x100|0x2|0x80, uintptr(x), uintptr(y), 0, hwnd, 0) // RETURNCMD|RIGHTBUTTON|NONOTIFY
	pPostMessage.Call(hwnd, 0, 0, 0)
	switch cmd {
	case menuOpen:
		go tray.acts.open()
	case menuPause:
		tray.acts.pause()
		go setTip(tipText())
	case menuQuit:
		go tray.acts.quit()
	}
}

func wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch {
	case msg == trayMsg:
		switch lp & 0xFFFF {
		case ninSelect, ninKeySelect, ninBalloonClick:
			go tray.acts.open()
		case wmContextMenu:
			x, y := int32(int16(wp&0xFFFF)), int32(int16((wp>>16)&0xFFFF))
			if x == 0 && y == 0 {
				var pt [2]int32
				pGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
				x, y = pt[0], pt[1]
			}
			showMenu(hwnd, x, y)
		}
		return 0
	case tray.taskbarCreated != 0 && msg == tray.taskbarCreated:
		tray.mu.Lock()
		if tray.ok {
			trayAdd()
		}
		tray.mu.Unlock()
		return 0
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wp, lp)
	return r
}

// runTray shows the notification-area icon and runs its message loop.
// It returns straight away if the icon can't be created.
func runTray(acts trayActions) {
	runtime.LockOSThread()
	tray.acts = acts
	hInst, _, _ := pGetModuleHandle.Call(0)
	cls := u16("ClipBridgeTray")
	wc := wndClassEx{
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hInst,
		LpszClassName: cls,
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if r, _, _ := pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return
	}
	hwnd, _, _ := pCreateWindowEx.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(u16("ClipBridge"))),
		0, 0, 0, 0, 0, 0, 0, hInst, 0)
	if hwnd == 0 {
		return
	}
	tray.taskbarCreated, _, _ = pRegisterWindowMessage.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))

	sm := func(i uintptr) uintptr { r, _, _ := pGetSystemMetrics.Call(i); return r }
	small, _, _ := pLoadImage.Call(hInst, 1, 1, sm(49), sm(50), 0) // IMAGE_ICON, SM_CXSMICON
	big, _, _ := pLoadImage.Call(hInst, 1, 1, sm(11), sm(12), 0)   // SM_CXICON
	if small == 0 {
		small, _, _ = pLoadIcon.Call(0, 32512) // IDI_APPLICATION
	}
	if big == 0 {
		big = small
	}

	tray.mu.Lock()
	tray.hwnd = hwnd
	tray.bigIcon = big
	tray.nid.CbSize = uint32(unsafe.Sizeof(tray.nid))
	tray.nid.HWnd = hwnd
	tray.nid.UID = 1
	tray.nid.UCallbackMessage = trayMsg
	tray.nid.HIcon = small
	copyU16(tray.nid.SzTip[:], tipText())
	trayAdd()
	tray.ok = true
	tray.mu.Unlock()

	var m msgT
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

var _ = errors.New
