//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"runtime"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	cfUnicodeText = 13
	cfDIB         = 8
	cfDIBV5       = 17
	gmemMoveable  = 0x0002
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	pOpenClipboard         = user32.NewProc("OpenClipboard")
	pCloseClipboard        = user32.NewProc("CloseClipboard")
	pEmptyClipboard        = user32.NewProc("EmptyClipboard")
	pGetClipboardData      = user32.NewProc("GetClipboardData")
	pSetClipboardData      = user32.NewProc("SetClipboardData")
	pIsFormatAvailable     = user32.NewProc("IsClipboardFormatAvailable")
	pRegisterFormat        = user32.NewProc("RegisterClipboardFormatW")
	pGetClipboardSeqNumber = user32.NewProc("GetClipboardSequenceNumber")
	pGlobalAlloc           = kernel32.NewProc("GlobalAlloc")
	pGlobalFree            = kernel32.NewProc("GlobalFree")
	pGlobalLock            = kernel32.NewProc("GlobalLock")
	pGlobalUnlock          = kernel32.NewProc("GlobalUnlock")
	pGlobalSize            = kernel32.NewProc("GlobalSize")
	cfPNG                  uintptr
	cfExclude              uintptr // password managers set these to keep copies private
	cfViewerIgnore         uintptr
	cfHistoryOK            uintptr
	worker                 = make(chan func())
)

// All clipboard calls run on one locked OS thread, because Windows ties an
// open clipboard to the thread that opened it.
func clipInit() error {
	go func() {
		runtime.LockOSThread()
		for f := range worker {
			f()
		}
	}()
	reg := func(n string) uintptr {
		p, _ := syscall.UTF16PtrFromString(n)
		r, _, _ := pRegisterFormat.Call(uintptr(unsafe.Pointer(p)))
		return r
	}
	cfPNG = reg("PNG")
	cfExclude = reg("ExcludeClipboardContentFromMonitorProcessing")
	cfViewerIgnore = reg("Clipboard Viewer Ignore")
	cfHistoryOK = reg("CanIncludeInClipboardHistory")
	if cfPNG == 0 {
		return errors.New("could not register PNG clipboard format")
	}
	return nil
}

func onWorker(f func()) {
	done := make(chan struct{})
	worker <- func() { f(); close(done) }
	<-done
}

func clipSeq() uint32 {
	r, _, _ := pGetClipboardSeqNumber.Call()
	return uint32(r)
}

func openClipboard() error {
	for i := 0; i < 25; i++ {
		if r, _, _ := pOpenClipboard.Call(0); r != 0 {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errors.New("clipboard is busy (another program has it open)")
}

func closeClipboard() { pCloseClipboard.Call() }

func available(format uintptr) bool {
	r, _, _ := pIsFormatAvailable.Call(format)
	return r != 0
}

// readGlobal copies the bytes behind a clipboard handle.
func readGlobal(format uintptr) ([]byte, error) {
	h, _, _ := pGetClipboardData.Call(format)
	if h == 0 {
		return nil, fmt.Errorf("no data for format %d", format)
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return nil, errors.New("GlobalLock failed")
	}
	defer pGlobalUnlock.Call(h)
	n, _, _ := pGlobalSize.Call(h)
	src := unsafe.Slice((*byte)(unsafe.Pointer(p)), int(n))
	out := make([]byte, len(src))
	copy(out, src)
	return out, nil
}

func setGlobal(format uintptr, data []byte) error {
	size := len(data)
	if size == 0 {
		size = 1
	}
	h, _, _ := pGlobalAlloc.Call(gmemMoveable, uintptr(size))
	if h == 0 {
		return errors.New("GlobalAlloc failed")
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		pGlobalFree.Call(h)
		return errors.New("GlobalLock failed")
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(p)), size), data)
	pGlobalUnlock.Call(h)
	if r, _, _ := pSetClipboardData.Call(format, h); r == 0 {
		pGlobalFree.Call(h)
		return fmt.Errorf("SetClipboardData failed for format %d", format)
	}
	return nil
}

func clipRead() (mime string, data []byte, err error) {
	onWorker(func() {
		if err = openClipboard(); err != nil {
			return
		}
		defer closeClipboard()
		if private() {
			err = errSkip
			return
		}
		switch {
		case available(cfUnicodeText):
			var raw []byte
			if raw, err = readGlobal(cfUnicodeText); err != nil {
				return
			}
			u := make([]uint16, len(raw)/2)
			for i := range u {
				u[i] = binary.LittleEndian.Uint16(raw[i*2:])
			}
			for i, c := range u {
				if c == 0 {
					u = u[:i]
					break
				}
			}
			mime, data = "text/plain", []byte(string(utf16.Decode(u)))
		case available(cfPNG):
			var raw []byte
			if raw, err = readGlobal(cfPNG); err != nil {
				return
			}
			mime, data = "image/png", trimPNG(raw)
		case available(cfDIBV5) || available(cfDIB):
			f := uintptr(cfDIB)
			if available(cfDIBV5) {
				f = cfDIBV5
			}
			var raw []byte
			if raw, err = readGlobal(f); err != nil {
				return
			}
			var img image.Image
			if img, err = dibToImage(raw); err != nil {
				return
			}
			var buf bytes.Buffer
			if err = png.Encode(&buf, img); err != nil {
				return
			}
			mime, data = "image/png", buf.Bytes()
		default:
			err = errEmpty
		}
	})
	return
}

// private reports whether the copying app (e.g. a password manager) asked
// clipboard tools not to record this content.
func private() bool {
	if (cfExclude != 0 && available(cfExclude)) || (cfViewerIgnore != 0 && available(cfViewerIgnore)) {
		return true
	}
	if cfHistoryOK != 0 && available(cfHistoryOK) {
		if b, err := readGlobal(cfHistoryOK); err == nil && len(b) >= 4 &&
			b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0 {
			return true
		}
	}
	return false
}

func clipWriteText(s string) (err error) {
	u := utf16.Encode([]rune(s))
	u = append(u, 0)
	b := make([]byte, len(u)*2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	onWorker(func() {
		if err = openClipboard(); err != nil {
			return
		}
		defer closeClipboard()
		pEmptyClipboard.Call()
		err = setGlobal(cfUnicodeText, b)
	})
	return
}

func clipWriteImage(pngBytes []byte, img image.Image) (err error) {
	dib := imageToDIB(img)
	onWorker(func() {
		if err = openClipboard(); err != nil {
			return
		}
		defer closeClipboard()
		pEmptyClipboard.Call()
		// PNG keeps transparency for apps that understand it (browsers, Office);
		// the DIB is what everything else (Paint, chat apps) pastes.
		if e := setGlobal(cfPNG, pngBytes); e != nil {
			err = e
		}
		if e := setGlobal(cfDIB, dib); e != nil {
			err = e
		}
	})
	return
}
