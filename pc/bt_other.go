//go:build !windows && !linux

package main

import (
	"errors"
	"io"
)

func startBluetooth(func(io.ReadWriteCloser)) (func(), string, error) {
	return nil, "", errors.New("Bluetooth is only available in the Windows and Linux versions")
}
