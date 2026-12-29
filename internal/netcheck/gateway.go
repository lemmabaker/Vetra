package netcheck

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
	"vetra/internal/core"
)

// Discord's web API can remain reachable when the WSS gateway is blocked.
// Read just the anonymous Hello, never authenticate or send account data.
func gateway(ctx context.Context, address string, exclude []string, dial *websocket.Dialer) (value core.Check) {
	value.ID = "gateway"
	if core.Matches("gateway.discord.gg", exclude) {
		value.Ignored = true
		return
	}
	start := time.Now()
	defer func() { value.MS = max(1, int(time.Since(start).Milliseconds())) }()
	header := http.Header{"User-Agent": {""}}
	conn, resp, err := dial.DialContext(ctx, address, header)
	if resp != nil {
		value.Code = resp.StatusCode
		if resp.Body != nil {
			defer resp.Body.Close()
		}
	}
	if err != nil {
		value.Issue = issue(err)
		if value.Code != 0 && value.Code != 101 {
			value.Issue = "http"
		}
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	} else {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	}
	conn.SetReadLimit(4096)
	typ, body, err := conn.ReadMessage()
	if err != nil {
		value.Issue = issue(err)
		return
	}
	var message struct {
		Op   int `json:"op"`
		Data struct {
			Interval int `json:"heartbeat_interval"`
		} `json:"d"`
	}
	value.OK = typ == websocket.TextMessage && value.Code == 101 && json.Unmarshal(body, &message) == nil && message.Op == 10 && message.Data.Interval > 0
	if !value.OK {
		value.Issue = "content"
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(150*time.Millisecond))
	return
}
func gatewayDialer(dial func(context.Context, string, string) (net.Conn, error)) *websocket.Dialer {
	return &websocket.Dialer{HandshakeTimeout: 4 * time.Second, NetDialContext: dial, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
}
