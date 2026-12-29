package main

import (
	_ "embed"
	"runtime"
)

// Native black-and-alpha masks. AppKit applies the menu bar's current
// contrast and highlight colour. No file I/O or web view at login.
//
//go:embed assets/MenuLogo.png
var menuStandard []byte

//go:embed assets/MenuLogo@2x.png
var menuRetina []byte

func installMenuLogo(button id) {
	dim := size{Width: 20, Height: 18}
	img := send(send(class("NSImage"), "alloc"), "initWithSize:", dim)
	if img != 0 {
		defer send(img, "release")
		for _, raw := range [][]byte{menuStandard, menuRetina} {
			if len(raw) == 0 {
				continue
			}
			data := send(class("NSData"), "dataWithBytes:length:", &raw[0], uintptr(len(raw)))
			runtime.KeepAlive(raw)
			if data == 0 {
				continue
			}
			rep := send(class("NSBitmapImageRep"), "imageRepWithData:", data)
			if rep != 0 {
				send(rep, "setSize:", dim)
				send(img, "addRepresentation:", rep)
			}
		}
		if send(send(img, "representations"), "count") != 0 {
			send(img, "setTemplate:", true)
			send(img, "setAccessibilityDescription:", text("Vetra"))
			send(button, "setTitle:", text(""))
			send(button, "setImage:", img)
			return
		}
	}
	send(button, "setTitle:", text("V"))
}
