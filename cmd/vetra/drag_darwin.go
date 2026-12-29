package main

import (
	"encoding/json"
	"math"

	"github.com/ebitengine/purego/objc"
)

// Four transparent, non-focusable siblings of WKWebView own only the empty
// strips of the header. The web page can report layout, never synthesize an
// event, set window coordinates, or initiate a drag through the bridge.
type windowHeader struct {
	root     id
	areas    [4]id
	measured bool
}

func (h *windowHeader) install(window, web id, bounds rect) {
	dragClass, err := objc.RegisterClass("VetraHeaderSpace", objc.GetClass("NSView"), nil, nil, []objc.MethodDef{
		{Cmd: named("acceptsFirstMouse:"), Fn: func(id, sel, id) bool { return true }},
		{Cmd: named("mouseDown:"), Fn: func(view id, _ sel, event id) {
			w := send(view, "window")
			if w != 0 && send(event, "window") == w && send(event, "type") == 1 && nativeBool(w, "isMovable") {
				send(w, "performWindowDragWithEvent:", event)
			}
		}},
	})
	if err != nil {
		panic(err)
	}
	h.root = send(send(class("NSView"), "alloc"), "initWithFrame:", bounds)
	send(window, "setMovable:", true)
	send(window, "setContentView:", h.root)
	send(h.root, "release")
	send(web, "setFrame:", objc.Send[rect](h.root, named("bounds")))
	send(h.root, "addSubview:", web)
	for i := range h.areas {
		v := send(send(id(dragClass), "alloc"), "initWithFrame:", rect{})
		// Track the top edge natively, even during a live resize.
		mask := uint64(8)
		if i == 0 {
			mask |= 2
		}
		send(v, "setAutoresizingMask:", mask)
		send(v, "setAccessibilityElement:", false)
		send(h.root, "addSubview:", v)
		send(v, "release")
		h.areas[i] = v
	}
	h.reset()
}

func (h *windowHeader) reset() {
	h.measured = false
	if h.root == 0 {
		return
	}
	s := objc.Send[rect](h.root, named("bounds")).Size
	h.place(0, s.Height, 90, 1, s.Width-3, 30)
	for _, v := range h.areas[1:] {
		send(v, "setHidden:", true)
	}
}

func (h *windowHeader) place(i int, height, left, top, right, bottom float64) {
	v := h.areas[i]
	send(v, "setHidden:", right <= left || bottom <= top)
	if right > left && bottom > top {
		send(v, "setFrame:", rect{Origin: point{X: left, Y: height - bottom}, Size: size{Width: right - left, Height: bottom - top}})
	}
}

// Layout is measured in CSS points, from the top left. The native container
// uses AppKit points, from the bottom left. Discard stale resize messages.
func (h *windowHeader) layout(raw string) {
	var a []float64
	if h.root == 0 || len(raw) > 192 || json.Unmarshal([]byte(raw), &a) != nil || len(a) != 9 {
		return
	}
	s := objc.Send[rect](h.root, named("bounds")).Size
	w, height, top, bottom, brand, navLeft, navRight, tools, main := a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7], a[8]
	if math.Abs(s.Width-w) > 1 || math.Abs(s.Height-height) > 1 ||
		top < 30 || top > 48 || bottom < top+32 || bottom > top+48 || main < bottom || main > 116 ||
		brand < 90 || navLeft < brand || navRight < navLeft+150 || tools < navRight || tools > w-66 {
		return
	}
	h.place(0, height, 90, 1, w-3, top)
	h.place(1, height, brand+2, top, navLeft-2, bottom)
	h.place(2, height, navRight+2, top, tools-2, bottom)
	h.place(3, height, 3, bottom+1, w-3, main-2)
	h.measured = true
}
