//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Windows Bluetooth: an RFCOMM socket (Winsock AF_BTH) plus an SDP service
// record, so Android can find the service by its UUID on a paired PC.

var (
	ws2 = syscall.NewLazyDLL("ws2_32.dll")

	pWSAStartup    = ws2.NewProc("WSAStartup")
	pSocket        = ws2.NewProc("socket")
	pBind          = ws2.NewProc("bind")
	pListen        = ws2.NewProc("listen")
	pAccept        = ws2.NewProc("accept")
	pRecv          = ws2.NewProc("recv")
	pSend          = ws2.NewProc("send")
	pCloseSocket   = ws2.NewProc("closesocket")
	pGetSockName   = ws2.NewProc("getsockname")
	pWSASetService = ws2.NewProc("WSASetServiceW")
	pWSAGetLastErr = ws2.NewProc("WSAGetLastError")
)

const (
	afBTH          = 32
	sockStream     = 1
	bthprotoRFCOMM = 3
	nsBTH          = 16
	invalidSocket  = ^uintptr(0)
	sockaddrBthLen = 30 // packed SOCKADDR_BTH
)

type wsaGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

func parseGUID(s string) wsaGUID {
	h := strings.ReplaceAll(s, "-", "")
	b := func(i int) byte { v, _ := strconv.ParseUint(h[i:i+2], 16, 8); return byte(v) }
	d1, _ := strconv.ParseUint(h[0:8], 16, 32)
	d2, _ := strconv.ParseUint(h[8:12], 16, 16)
	d3, _ := strconv.ParseUint(h[12:16], 16, 16)
	g := wsaGUID{Data1: uint32(d1), Data2: uint16(d2), Data3: uint16(d3)}
	for i := 0; i < 8; i++ {
		g.Data4[i] = b(16 + i*2)
	}
	return g
}

type socketAddress struct {
	LpSockaddr      uintptr
	ISockaddrLength int32
}

type csAddrInfo struct {
	LocalAddr   socketAddress
	RemoteAddr  socketAddress
	ISocketType int32
	IProtocol   int32
}

type wsaQuerySet struct {
	DwSize                  uint32
	LpszServiceInstanceName *uint16
	LpServiceClassID        *wsaGUID
	LpVersion               uintptr
	LpszComment             *uint16
	DwNameSpace             uint32
	LpNSProviderID          uintptr
	LpszContext             *uint16
	DwNumberOfProtocols     uint32
	LpafpProtocols          uintptr
	LpszQueryString         *uint16
	DwNumberOfCsAddrs       uint32
	LpcsaBuffer             *csAddrInfo
	DwOutputFlags           uint32
	LpBlob                  uintptr
}

func wsaErr(what string) error {
	code, _, _ := pWSAGetLastErr.Call()
	return fmt.Errorf("%s failed (Winsock error %d)", what, code)
}

// btConn is one accepted Bluetooth connection.
type btConn struct {
	s    uintptr
	once sync.Once
}

func (c *btConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	n, _, _ := pRecv.Call(c.s, uintptr(unsafe.Pointer(&p[0])), uintptr(len(p)), 0)
	r := int32(n)
	if r == 0 {
		return 0, io.EOF
	}
	if r < 0 {
		return 0, wsaErr("recv")
	}
	return int(r), nil
}

func (c *btConn) Write(p []byte) (int, error) {
	done := 0
	for done < len(p) {
		n, _, _ := pSend.Call(c.s, uintptr(unsafe.Pointer(&p[done])), uintptr(len(p)-done), 0)
		if int32(n) <= 0 {
			return done, wsaErr("send")
		}
		done += int(int32(n))
	}
	return done, nil
}

func (c *btConn) Close() error {
	c.once.Do(func() { pCloseSocket.Call(c.s) })
	return nil
}

// startBluetooth listens for ClipBridge Bluetooth connections. It returns a
// function that stops listening.
func startBluetooth(serve func(io.ReadWriteCloser)) (func(), string, error) {
	var wsa [512]byte
	pWSAStartup.Call(0x0202, uintptr(unsafe.Pointer(&wsa[0])))

	s, _, _ := pSocket.Call(afBTH, sockStream, bthprotoRFCOMM)
	if s == invalidSocket {
		return nil, "", errors.New("no Bluetooth adapter found, or Bluetooth is turned off")
	}
	// Bind to any free RFCOMM channel.
	var addr [sockaddrBthLen]byte
	binary.LittleEndian.PutUint16(addr[0:], afBTH)
	binary.LittleEndian.PutUint32(addr[26:], 0xFFFFFFFF) // BT_PORT_ANY
	if r, _, _ := pBind.Call(s, uintptr(unsafe.Pointer(&addr[0])), sockaddrBthLen); int32(r) != 0 {
		err := wsaErr("Bluetooth bind")
		pCloseSocket.Call(s)
		return nil, "", err
	}
	if r, _, _ := pListen.Call(s, 4); int32(r) != 0 {
		err := wsaErr("Bluetooth listen")
		pCloseSocket.Call(s)
		return nil, "", err
	}
	nameLen := int32(sockaddrBthLen)
	pGetSockName.Call(s, uintptr(unsafe.Pointer(&addr[0])), uintptr(unsafe.Pointer(&nameLen)))
	channel := binary.LittleEndian.Uint32(addr[26:])

	// Advertise the service (SDP) so phones can find it by UUID.
	guid := parseGUID(BluetoothUUID)
	name, _ := syscall.UTF16PtrFromString("ClipBridge")
	comment, _ := syscall.UTF16PtrFromString("ClipBridge clipboard sync")
	csa := csAddrInfo{
		LocalAddr:   socketAddress{uintptr(unsafe.Pointer(&addr[0])), sockaddrBthLen},
		ISocketType: sockStream,
		IProtocol:   bthprotoRFCOMM,
	}
	qs := wsaQuerySet{
		LpszServiceInstanceName: name,
		LpServiceClassID:        &guid,
		LpszComment:             comment,
		DwNameSpace:             nsBTH,
		DwNumberOfCsAddrs:       1,
		LpcsaBuffer:             &csa,
	}
	qs.DwSize = uint32(unsafe.Sizeof(qs))
	if r, _, _ := pWSASetService.Call(uintptr(unsafe.Pointer(&qs)), 0, 0); int32(r) != 0 { // RNRSERVICE_REGISTER
		err := wsaErr("Bluetooth service registration")
		pCloseSocket.Call(s)
		return nil, "", err
	}

	var stopped sync.Once
	stop := func() {
		stopped.Do(func() {
			pWSASetService.Call(uintptr(unsafe.Pointer(&qs)), 2, 0) // RNRSERVICE_DELETE
			pCloseSocket.Call(s)
		})
	}
	go func() {
		// keep these alive while the service record exists
		defer func() { _ = addr; _ = guid; _ = name; _ = comment; _ = csa }()
		for {
			c, _, _ := pAccept.Call(s, 0, 0)
			if c == invalidSocket {
				return // stopped
			}
			go serve(&btConn{s: c})
		}
	}()
	return stop, fmt.Sprintf("listening on channel %d", channel), nil
}
