//go:build linux

// Bluetooth on Linux: ClipBridge registers its service with BlueZ (the Linux
// Bluetooth stack) over D-Bus. BlueZ advertises it, accepts the phone's
// RFCOMM connection and hands ClipBridge the connected socket.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"

	"github.com/godbus/dbus/v5"
)

const btProfilePath = dbus.ObjectPath("/org/clipbridge/bluetooth")

type btProfile struct {
	serve func(io.ReadWriteCloser)
}

func (p *btProfile) Release() *dbus.Error { return nil }

func (p *btProfile) NewConnection(dev dbus.ObjectPath, fd dbus.UnixFD, _ map[string]dbus.Variant) *dbus.Error {
	_ = syscall.SetNonblock(int(fd), false)
	f := os.NewFile(uintptr(fd), "bluetooth:"+string(dev))
	if f == nil {
		return dbus.MakeFailedError(errors.New("bad socket"))
	}
	go p.serve(f)
	return nil
}

func (p *btProfile) RequestDisconnection(dbus.ObjectPath) *dbus.Error { return nil }

// btAdapterPowered reports whether there is a Bluetooth adapter that's on.
func btAdapterPowered(c *dbus.Conn) (found, powered bool) {
	var objs map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := c.Object("org.bluez", "/").Call("org.freedesktop.DBus.ObjectManager.GetManagedObjects", 0).Store(&objs); err != nil {
		return false, false
	}
	for _, ifaces := range objs {
		if a, ok := ifaces["org.bluez.Adapter1"]; ok {
			found = true
			if v, ok := a["Powered"].Value().(bool); ok && v {
				powered = true
			}
		}
	}
	return
}

func startBluetooth(serve func(io.ReadWriteCloser)) (func(), string, error) {
	c, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, "", fmt.Errorf("can't reach the system bus: %v", err)
	}
	found, powered := btAdapterPowered(c)
	switch {
	case !found:
		c.Close()
		return nil, "", errors.New("no Bluetooth adapter found (is BlueZ / bluetoothd running?)")
	case !powered:
		c.Close()
		return nil, "", errors.New("Bluetooth is turned off")
	}
	if err := c.Export(&btProfile{serve: serve}, btProfilePath, "org.bluez.Profile1"); err != nil {
		c.Close()
		return nil, "", err
	}
	opts := map[string]dbus.Variant{
		"Name":                  dbus.MakeVariant("ClipBridge"),
		"Role":                  dbus.MakeVariant("server"),
		"RequireAuthentication": dbus.MakeVariant(true), // paired devices only
		"RequireAuthorization":  dbus.MakeVariant(false),
		"AutoConnect":           dbus.MakeVariant(false),
	}
	mgr := c.Object("org.bluez", "/org/bluez")
	if call := mgr.Call("org.bluez.ProfileManager1.RegisterProfile", 0, btProfilePath, strings.ToLower(BluetoothUUID), opts); call.Err != nil {
		c.Close()
		return nil, "", fmt.Errorf("BlueZ refused the service: %v", call.Err)
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			mgr.Call("org.bluez.ProfileManager1.UnregisterProfile", 0, btProfilePath)
			c.Close()
		})
	}
	return stop, "registered with BlueZ", nil
}
