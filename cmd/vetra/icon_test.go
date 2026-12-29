package main

import (
	"bytes"
	"encoding/binary"
	"image/color"
	"image/png"
	"os"
	"testing"
)

func TestMenuArtwork(t *testing.T) {
	for name, scale := range map[string]int{"MenuLogo.png": 1, "MenuLogo@2x.png": 2} {
		data, err := os.ReadFile("assets/" + name)
		if err != nil {
			t.Fatal(err)
		}
		m, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		w, h := m.Bounds().Dx(), m.Bounds().Dy()
		if w != 20*scale || h != 18*scale {
			t.Fatal(name, w, h)
		}
		var weight uint64
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				r, g, b, a := m.At(x, y).RGBA()
				if r+g+b != 0 {
					t.Fatal("menu ink must come from AppKit")
				}
				weight += uint64(a)
			}
		}
		fraction := float64(weight) / float64(w*h*65535)
		if fraction < .21 || fraction > .46 {
			t.Fatal("invisible or boxed template", name, fraction)
		}
	}
}

// Tapered sides can expose the white system backing when macOS fits
// legacy artwork to its mask. Check coverage in every supplied scale.
func TestApplicationIconHasCleanEdges(t *testing.T) {
	src, err := os.ReadFile("../../packaging/Vetra.icns")
	if err != nil {
		t.Fatal(err)
	}
	if len(src) < 8 || string(src[:4]) != "icns" || int(binary.BigEndian.Uint32(src[4:])) != len(src) {
		t.Fatal("invalid ICNS header")
	}
	want := map[string]int{"ic07": 128, "ic08": 256, "ic09": 512, "ic10": 1024, "ic11": 32, "ic12": 64, "ic13": 256, "ic14": 512}
	for rest := src[8:]; len(rest) > 0; {
		if len(rest) < 8 {
			t.Fatal("short chunk")
		}
		key := string(rest[:4])
		length := int(binary.BigEndian.Uint32(rest[4:]))
		n := want[key]
		if n == 0 || length <= 8 || length > len(rest) {
			t.Fatal(key, length)
		}
		img, err := png.Decode(bytes.NewReader(rest[8:length]))
		if err != nil || img.Bounds().Dx() != n || img.Bounds().Dy() != n {
			t.Fatal(key, n, err)
		}
		for j := 0; j < n; j++ {
			for _, pos := range [][2]int{{0, j}, {j, 0}, {n - 1, j}, {j, n - 1}} {
				if _, _, _, a := img.At(pos[0], pos[1]).RGBA(); a != 0 {
					t.Fatal("unexpected opaque canvas edge", key)
				}
			}
		}
		for j := n * 36 / 100; j < n*64/100; j++ {
			inset := (n*100 + 1023) / 1024
			for _, pos := range [][2]int{{inset, j}, {j, inset}, {n - 1 - inset, j}, {j, n - 1 - inset}} {
				c := color.NRGBAModel.Convert(img.At(pos[0], pos[1])).(color.NRGBA)
				if c.A < 250 || (c.R > 193 && c.G > 193 && c.B > 193) {
					t.Fatal("white rim or missing coverage", key, pos, c)
				}
			}
		}
		delete(want, key)
		rest = rest[length:]
	}
	if len(want) != 0 {
		t.Fatal("missing scales", want)
	}
}
