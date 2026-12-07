package main

import (
	"bytes"
	"image"
	"strings"
)

// clipboard is the PC clipboard. The real one is Windows'; tests use an
// in-memory one per simulated PC.
type clipboard interface {
	Seq() uint32
	Read() (mime string, data []byte, err error)
	WriteText(s string) error
	WriteImage(png []byte, img image.Image) error
}

type sysClipboard struct{}

func (sysClipboard) Seq() uint32                              { return clipSeq() }
func (sysClipboard) Read() (string, []byte, error)            { return clipRead() }
func (sysClipboard) WriteText(s string) error                 { return clipWriteText(s) }
func (sysClipboard) WriteImage(p []byte, i image.Image) error { return clipWriteImage(p, i) }

// setClipboard puts history-format content (LF text or PNG) on the clipboard.
func setClipboard(cb clipboard, mime string, data []byte) error {
	if mime == "text/plain" {
		return cb.WriteText(strings.ReplaceAll(string(data), "\n", "\r\n"))
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	return cb.WriteImage(data, img)
}
