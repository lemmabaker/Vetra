package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

func TestDraggableWindowHeader(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "VETRA_DRY_DRAG=1")
	data, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(data), "OK AppKit header") {
		t.Fatalf("%v: %s", err, data)
	}
	t.Log(strings.TrimSpace(string(data)))
}

// AppKit dispatches to real native drag views, but a test window consumes
// performWindowDragWithEvent: without moving the user's cursor or windows.
func exerciseHeader() {
	_, err := purego.Dlopen("/System/Library/Frameworks/Cocoa.framework/Cocoa", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	pool := send(class("NSAutoreleasePool"), "new")
	defer send(pool, "drain")
	app := send(class("NSApplication"), "sharedApplication")
	send(app, "setActivationPolicy:", 2)
	var received id
	wc, err := objc.RegisterClass("VetraDragProbeWindow", objc.GetClass("NSWindow"), nil, nil, []objc.MethodDef{
		{Cmd: named("performWindowDragWithEvent:"), Fn: func(_ id, _ sel, event id) { received = event }},
	})
	if err != nil {
		panic(err)
	}
	var current id
	kind := uint64(1)
	ec, err := objc.RegisterClass("VetraDragProbeEvent", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: named("window"), Fn: func(id, sel) id { return current }},
		{Cmd: named("type"), Fn: func(id, sel) uint64 { return kind }},
	})
	if err != nil {
		panic(err)
	}
	event := send(id(ec), "new")
	defer send(event, "release")
	dim := rect{Size: size{Width: 820, Height: 604}}
	w := send(send(id(wc), "alloc"), "initWithContentRect:styleMask:backing:defer:", dim, uint64(1|2|4|8|1<<15), 2, false)
	defer send(w, "release")
	configureDesktopWindow(w)
	behavior := uint64(send(w, "collectionBehavior"))
	const foreignSpaces = (1 << 0) | (1 << 1) | (1 << 7) | (1 << 8) | (1 << 11) | (1 << 17) | (1 << 18)
	assertMenu(desktopWindowOK(w) && behavior&foreignSpaces == 0, "window may join another app's Space")
	assertMenu(behavior&(1<<2|1<<9|1<<12|1<<16) == (1<<2|1<<9|1<<12|1<<16), "missing desktop policy")
	web := send(send(class("NSView"), "alloc"), "initWithFrame:", dim)
	defer send(web, "release")
	send(web, "setAutoresizingMask:", uint64(2|16))
	var h windowHeader
	h.install(w, web, dim)
	for _, sz := range []size{{Width: 820, Height: 604}, {Width: 635, Height: 532}, {Width: 1120, Height: 900}} {
		send(w, "setContentSize:", sz)
		s := objc.Send[rect](h.root, named("bounds")).Size
		assertMenu(s.Width == sz.Width && s.Height == sz.Height, "unexpected client bounds")
		left, right := int(s.Width/2)-120, int(s.Width/2)+120
		h.reset()
		h.layout("[10,10,35,75,120,180,405,520,95]")
		h.layout("[820,604,0,500,0,0,0,0,550]")
		assertMenu(!h.measured, "invalid header accepted")
		h.layout(fmt.Sprintf("[%d,%d,35,75,120,%d,%d,%d,95]", int(s.Width), int(s.Height), left, right, int(s.Width)-120))
		assertMenu(h.measured, "valid header rejected")
		hit := func(x, y float64) id {
			p := point{X: x, Y: s.Height - y}
			inParent := objc.Send[point](h.root, named("convertPoint:toView:"), p, send(h.root, "superview"))
			return send(h.root, "hitTest:", inParent)
		}
		for i, xy := range [4][2]float64{{s.Width / 2, 15}, {150, 57}, {s.Width - 150, 57}, {s.Width / 2, 81}} {
			v := hit(xy[0], xy[1])
			assertMenu(v == h.areas[i], "empty header region blocked")
			received = 0
			current = 0
			kind = 1
			send(v, "mouseDown:", event)
			assertMenu(received == 0, "foreign event")
			current = w
			kind = 3
			send(v, "mouseDown:", event)
			assertMenu(received == 0, "wrong button")
			kind = 1
			send(v, "mouseDown:", event)
			assertMenu(received == event, "original event lost")
		}
		for _, xy := range [][2]float64{{18, 12}, {69, 55}, {s.Width / 2, 55}, {s.Width - 51, 55}, {s.Width / 2, 126}} {
			assertMenu(hit(xy[0], xy[1]) == web, "covered native controls or web UI")
		}
	}
	fmt.Println("OK AppKit header, managed desktop, no Split View, 3 sizes, 4 zones, original mouse-down, controls excluded")
}
