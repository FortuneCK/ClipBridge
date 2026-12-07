package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
)

// trimPNG drops padding after the IEND chunk (GlobalSize can round up).
func trimPNG(b []byte) []byte {
	i := bytes.LastIndex(b, []byte("IEND"))
	if i >= 0 && i+8 <= len(b) {
		return b[:i+8]
	}
	return b
}

func dibToImage(b []byte) (image.Image, error) {
	if len(b) < 40 {
		return nil, errors.New("bitmap header too short")
	}
	le32 := func(o int) uint32 { return binary.LittleEndian.Uint32(b[o:]) }
	hs := int(le32(0))
	w := int(int32(le32(4)))
	hgt := int(int32(le32(8)))
	bpp := int(binary.LittleEndian.Uint16(b[14:]))
	comp := le32(16)
	if bpp != 24 && bpp != 32 {
		return nil, fmt.Errorf("%d-bit bitmaps are not supported", bpp)
	}
	if comp != 0 && comp != 3 {
		return nil, errors.New("compressed bitmaps are not supported")
	}
	off := hs
	if comp == 3 && hs == 40 {
		off += 12
	}
	bottomUp := hgt > 0
	if hgt < 0 {
		hgt = -hgt
	}
	if w <= 0 || hgt <= 0 || w > 30000 || hgt > 30000 {
		return nil, errors.New("bad bitmap size")
	}
	stride := ((w*bpp + 31) / 32) * 4
	if off+stride*hgt > len(b) {
		return nil, errors.New("bitmap data truncated")
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, hgt))
	step := bpp / 8
	anyAlpha := false
	for y := 0; y < hgt; y++ {
		sy := y
		if bottomUp {
			sy = hgt - 1 - y
		}
		row := b[off+sy*stride:]
		for x := 0; x < w; x++ {
			px := row[x*step:]
			o := img.PixOffset(x, y)
			img.Pix[o+0] = px[2]
			img.Pix[o+1] = px[1]
			img.Pix[o+2] = px[0]
			a := byte(255)
			if bpp == 32 {
				a = px[3]
				if a != 0 {
					anyAlpha = true
				}
			}
			img.Pix[o+3] = a
		}
	}
	if bpp == 32 && !anyAlpha { // many apps leave alpha at 0: treat as opaque
		for i := 3; i < len(img.Pix); i += 4 {
			img.Pix[i] = 255
		}
	}
	return img, nil
}

func imageToDIB(src image.Image) []byte {
	bnd := src.Bounds()
	img := image.NewNRGBA(image.Rect(0, 0, bnd.Dx(), bnd.Dy()))
	draw.Draw(img, img.Bounds(), src, bnd.Min, draw.Src)
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := make([]byte, 40+w*h*4)
	put32 := func(o int, v uint32) { binary.LittleEndian.PutUint32(out[o:], v) }
	put32(0, 40)
	put32(4, uint32(w))
	put32(8, uint32(h)) // positive height = bottom-up rows
	binary.LittleEndian.PutUint16(out[12:], 1)
	binary.LittleEndian.PutUint16(out[14:], 32)
	put32(16, 0) // BI_RGB
	put32(20, uint32(w*h*4))
	for y := 0; y < h; y++ {
		row := out[40+(h-1-y)*w*4:]
		for x := 0; x < w; x++ {
			o := img.PixOffset(x, y)
			row[x*4+0] = img.Pix[o+2]
			row[x*4+1] = img.Pix[o+1]
			row[x*4+2] = img.Pix[o+0]
			row[x*4+3] = img.Pix[o+3]
		}
	}
	return out
}
