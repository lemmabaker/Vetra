package netcheck

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"vetra/internal/core"
)

func TestVerifiedResponseTypes(t *testing.T) {
	for _, tc := range []struct {
		id     string
		status int
		body   string
		want   bool
	}{
		{"control", 200, "<TITLE>Success</TITLE>", true},
		{"control", 200, "<title>Sign in</title>", false},
		{"youtube", 204, "", true},
		{"video", 200, "access denied", false},
		{"video", 204, "", true},
		{"image", 200, "\xff\xd8\xff" + strings.Repeat("x", 509), true},
		{"image", 200, "\xff\xd8\xff", false},
		{"media", 200, "\x89PNG\r\n\x1a\n" + strings.Repeat("x", 120), true},
		{"media", 200, strings.Repeat("x", 160), false},
		{"discord", 200, `{"url":"wss://gateway.discord.gg"}`, true},
		{"discord", 200, `{"url":"wss://gateway.discord.gg.example.org"}`, false},
		{"discord", 200, `{"url":"http://gateway.discord.gg"}`, false},
		{"discord", 302, `{"url":"wss://gateway.discord.gg"}`, false},
		{"unknown", 200, "", false},
	} {
		if v := validate(tc.id, tc.status, []byte(tc.body)); v != tc.want {
			t.Error(tc.id, tc.status, v)
		}
	}
}
func TestProbeRejectsSubstitutions(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("User-Agent") != "" || r.Header.Get("Referer") != "" {
			t.Error("unexpected identity")
		}
		switch r.URL.Path {
		case "/204":
			w.WriteHeader(204)
		case "/302":
			http.Redirect(w, r, "/204", 302)
		case "/block":
			_, _ = w.Write([]byte("blocked"))
		case "/big":
			_, _ = w.Write([]byte("\xff\xd8\xff" + strings.Repeat("z", 65534)))
		}
	}))
	defer server.Close()
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for path, reason := range map[string]string{"/204": "", "/302": "http", "/block": "content", "/big": "content"} {
		id := "youtube"
		if path == "/big" {
			id = "image"
		}
		v := probe(context.Background(), client, endpoint{id, server.URL + path}, nil)
		if v.Issue != reason || v.OK != (reason == "") || v.MS < 1 {
			t.Fatal(v, reason)
		}
	}
	ignored := probe(context.Background(), client, endpoint{"video", "https://redirector.googlevideo.com/"}, []string{"googlevideo.com"})
	if !ignored.Ignored || calls.Load() != 4 {
		t.Fatal("exclusion or redirects not honored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := probe(ctx, client, endpoint{"youtube", server.URL + "/204"}, nil)
	if v.OK || v.Issue != "cancelled" {
		t.Fatal(v)
	}
}
func TestErrorTypes(t *testing.T) {
	for e, want := range map[error]string{
		&net.DNSError{Err: "invalid name"}: "dns", &tls.CertificateVerificationError{}: "certificate", context.DeadlineExceeded: "timeout", context.Canceled: "cancelled",
	} {
		if got := issue(&url.Error{Op: "Get", URL: "https://example.net", Err: e}); got != want {
			t.Fatal(got, want)
		}
	}
}
func TestGatewayRequiresHello(t *testing.T) {
	u := websocket.Upgrader{}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("User-Agent") != "" {
			t.Error("must not authenticate")
		}
		if r.URL.Path == "/limited" {
			http.Error(w, "limited", 429)
			return
		}
		conn, err := u.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		switch r.URL.Path {
		case "/valid":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`))
		case "/invalid":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"d":{"heartbeat_interval":45000}}`))
		case "/truncated":
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10}`))
		case "/binary":
			_ = conn.WriteMessage(websocket.BinaryMessage, []byte(`{"op":10,"d":{"heartbeat_interval":45000}}`))
		}
	}))
	defer srv.Close()
	address := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	d := gatewayDialer((&net.Dialer{}).DialContext)
	for _, test := range []string{"valid", "invalid", "truncated", "binary", "limited"} {
		v := gateway(ctx, address+"/"+test, nil, d)
		if (test == "valid") != v.OK || v.ID != "gateway" {
			t.Fatal(test, v)
		}
		if test == "limited" && (v.Code != 429 || v.Issue != "http") {
			t.Fatal(v)
		}
	}
	if v := gateway(ctx, address+"/valid", []string{"discord.gg"}, d); !v.Ignored || calls.Load() != 5 {
		t.Fatal("gateway not excluded")
	}
}
func TestOnlyExpectedTargets(t *testing.T) {
	ids := map[string]bool{}
	for _, v := range targets {
		u, err := url.Parse(v.url)
		if err != nil || u.User != nil || u.Hostname() == "" || ids[v.id] || u.Scheme != "https" && !(u.Scheme == "wss" && v.id == "gateway") {
			t.Fatal(v)
		}
		ids[v.id] = true
	}
	if len(ids) != core.BuiltinChecks || !ids["places"] || !ids["twitch"] || !ids["roblox"] {
		t.Fatal(ids)
	}
}

func TestWatchProbeOnlyPublicTLS(t *testing.T) {
	for _, bad := range []string{"::1", "fc00::1", "2606:4700:4700::1111", "::ffff:10.0.0.1", "0.0.0.0", "0.18.25.88", "127.0.0.1", "192.168.10.11", "10.1.1.1", "172.16.0.1", "100.64.1.22", "169.254.169.254", "192.0.2.31", "198.18.3.4", "203.0.113.8", "224.0.0.4", "255.255.255.255"} {
		addr := netip.MustParseAddr(bad)
		if publicIPv4(addr) {
			t.Error("accepted", bad)
		}
		got := site(context.Background(), "example.org", func(_ context.Context, network, host string) ([]netip.Addr, error) {
			if network != "ip4" || host != "example.org." {
				t.Error("bad lookup", network, host)
			}
			return []netip.Addr{addr}, nil
		}, func(context.Context, string, string) (net.Conn, error) { t.Fatal("unexpected dial"); return nil, nil })
		if !got.Ignored || got.Issue != "private" {
			t.Fatal(got)
		}
	}
	calls := 0
	got := site(context.Background(), "example.org", func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("93.184.216.34")}, nil
	}, func(_ context.Context, network, dest string) (net.Conn, error) {
		if network != "tcp4" || dest != "93.184.216.34:443" {
			t.Fatal("changed address or port", dest)
		}
		calls++
		return nil, errors.New("mock closed")
	})
	if got.OK || got.ID != "site:example.org" || calls != 1 {
		t.Fatal(got, calls)
	}
}
func TestWatchRejectsUntrustedTLS(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1) }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got := site(ctx, "never-trust.invalid", func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}, func(ctx context.Context, network, dest string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	})
	if got.OK || got.Issue != "certificate" || requests.Load() != 0 {
		t.Fatal("TLS not verified or HTTP was sent", got)
	}
}

func TestPrivacyOfAutomaticChecks(t *testing.T) {
	full := endpoints(core.ProbeOptions{})
	reduced := endpoints(core.ProbeOptions{ProfileOnly: true})
	if len(full) != core.BuiltinChecks || len(reduced) != 7 {
		t.Fatal(len(full), len(reduced))
	}
	for _, ep := range reduced {
		if (core.Check{ID: ep.id}).Independent() {
			t.Fatal("unnecessary background lookup", ep.id)
		}
	}
	var calls, resolved int
	resolve := func(_ context.Context, kind, host string) ([]netip.Addr, error) {
		resolved++
		if kind != "ip4" || host != "example.com." {
			t.Fatal(kind, host)
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("93.184.216.34")}, nil
	}
	dial := publicDialer(resolve, func(_ context.Context, netw, addr string) (net.Conn, error) {
		calls++
		if addr != "93.184.216.34:443" || netw != "tcp4" {
			t.Fatal("unsafe or unresolved dial", addr)
		}
		return nil, context.Canceled
	})
	for _, addr := range []string{"127.0.0.1:443", "example.com:80", "bad name:443", "example.com:443"} {
		if _, err := dial(context.Background(), "tcp", addr); err == nil {
			t.Fatal("unexpected success")
		}
	}
	if calls != 1 || resolved != 1 {
		t.Fatal(calls, resolved)
	}
}
