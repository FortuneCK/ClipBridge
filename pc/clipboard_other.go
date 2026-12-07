//go:build !windows && !linux

package main

import "image"

var defaultMem = &memClipboard{}

func clipInit() error                                  { return nil }
func clipSeq() uint32                                  { return defaultMem.Seq() }
func clipRead() (string, []byte, error)                { return defaultMem.Read() }
func clipWriteText(s string) error                     { return defaultMem.WriteText(s) }
func clipWriteImage(png []byte, img image.Image) error { return defaultMem.WriteImage(png, img) }
