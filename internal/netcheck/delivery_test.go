package netcheck

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestImageLinkIsNotAnOpenRedirect(t *testing.T) {
	for _, bad := range []string{"https://tr.rbxcdn.com.evil.example/a", "http://tr.rbxcdn.com/a", "https://tr.rbxcdn.com@127.0.0.1/a", "https://tr.rbxcdn.com/a?query=1", "https://tr.rbxcdn.com/../a", "https://evil.example", "https://tr.rbxcdn.com:1234/a", "file:///tmp/x", "https://tr.rbxcdn.com/%2Fx", "https://127.0.0.1/"} {
		if IconURL([]byte(fmt.Sprintf(`{"data":[{"targetId":155615604,"state":"Completed","imageUrl":%q}]}`, bad))) != "" {
			t.Fatal(bad)
		}
	}
	for _, raw := range []string{`{"data":[{"state":"Pending","targetId":155615604,"imageUrl":"https://tr.rbxcdn.com/i"}]}`, `{"data":[{"state":"Completed","targetId":1,"imageUrl":"https://tr.rbxcdn.com/i"}]}`, `{"errors":[{}]}`} {
		if IconURL([]byte(raw)) != "" {
			t.Fatal(raw)
		}
	}
}
func TestRobloxDownloadsAndValidatesActualImage(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 150, 150))); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	if !CompletePNG(data, 150) || CompletePNG(data[:len(data)-1], 150) || CompletePNG(data, 50) {
		t.Fatal("wrong PNG validation")
	}
	var n int
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		n++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("sent a credential")
		}
		switch r.URL.String() {
		case PlaceIcon:
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"targetId":155615604,"state":"Completed","imageUrl":"https://tr.rbxcdn.com/A1_2-X/150/150/Image/Png/noFilter"}]}`))}, nil
		case "https://tr.rbxcdn.com/A1_2-X/150/150/Image/Png/noFilter":
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
		default:
			t.Fatal("unexpected request")
		}
		return nil, io.EOF
	})}
	ep := endpoint{"places", PlaceIcon}
	for _, ex := range []string{"roblox.com", "tr.rbxcdn.com", "rbxcdn.com"} {
		if v := probe(context.Background(), client, ep, []string{ex}); !v.Ignored || n != 0 {
			t.Fatal(v, n)
		}
	}
	if v := probe(context.Background(), client, ep, nil); !v.OK || n != 2 {
		t.Fatal(v, n)
	}
	data = data[:len(data)-22]
	if v := probe(context.Background(), client, ep, nil); v.OK || v.Issue != "content" || n != 4 {
		t.Fatal("metadata alone is not success", v, n)
	}
}
func TestSettingsAndTwitchNeedWholeResponse(t *testing.T) {
	good := []byte(`{"applicationSettings":{"flag":true}}`)
	if !validate("roblox", 200, good) || validate("roblox", 200, good[:len(good)-1]) || validate("roblox", 200, []byte("{}")) || validate("roblox", 403, good) {
		t.Fatal("bootstrap validation")
	}
	jpg := []byte("\xff\xd8\xff" + strings.Repeat("x", 1300) + "\xff\xd9")
	if !validate("twitch", 200, jpg) || validate("twitch", 200, jpg[:len(jpg)-2]) || validate("twitch", 403, jpg) {
		t.Fatal("CDN validation")
	}
}
