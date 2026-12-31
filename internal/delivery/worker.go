package delivery

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"vetra/internal/core"
)

// The parent retains both loopback sockets until the DNS registration is gone.
// Losing the control pipe stops us even after an abrupt supervisor exit.
func Worker() error {
	if os.Geteuid() == 0 {
		return errors.New("DNS worker must not be privileged")
	}
	parent := bufio.NewScanner(os.Stdin)
	parent.Buffer(make([]byte, 4096), core.MaxRequest)
	var o Options
	if !parent.Scan() || json.Unmarshal(parent.Bytes(), &o) != nil {
		return errDNS
	}
	policy := o.policy()
	if len(policy.zones) == 0 {
		return errDNS
	}
	uf, tf := os.NewFile(3, "udp"), os.NewFile(4, "tcp")
	if uf == nil || tf == nil {
		return errDNS
	}
	udp, err := net.FilePacketConn(uf)
	uf.Close()
	if err != nil {
		return err
	}
	defer udp.Close()
	tcp, err := net.FileListener(tf)
	tf.Close()
	if err != nil {
		return err
	}
	defer tcp.Close()
	ua, ok := udp.LocalAddr().(*net.UDPAddr)
	ta, valid := tcp.Addr().(*net.TCPAddr)
	if !ok || !valid || !ua.IP.IsLoopback() || !ta.IP.IsLoopback() || ua.Port != ta.Port {
		return errDNS
	}
	servers := SystemServers()
	if len(servers) == 0 || !slices.Equal(servers, o.Servers) {
		return errDNS
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	replies := make(chan bool)
	go func() {
		defer cancel()
		for parent.Scan() {
			select {
			case replies <- parent.Text() == "ok":
			case <-ctx.Done():
				return
			}
		}
	}()
	var lock sync.Mutex
	out := json.NewEncoder(os.Stdout)
	route := func(ips []netip.Addr, mode string) error {
		lock.Lock()
		defer lock.Unlock()
		if err := out.Encode(Update{Edges: ips, Mode: mode}); err != nil {
			cancel()
			return err
		}
		select {
		case ok := <-replies:
			if ok {
				return nil
			}
			return errDNS
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(4 * time.Second):
			cancel()
			return errDNS
		}
	}
	regular := networkDNS(servers)
	h := handler{opts: policy, regular: regular, route: route}
	h.recordings = newRecordings(policy.zones, regular)
	if o.YouTube {
		h.video = newVideo(ctx, regular, o, func(mode string) { _ = route(nil, mode) })
	}
	if o.TwitchHD {
		h.stream = newStream()
		if o.Twitch2K {
			h.api = newAPI(h.stream)
		}
	}
	if o.Preview {
		h.preview = newPreview(regular, o.ExternalPreviewDNS)
	}
	// Acknowledge readiness without unsolicited DNS queries. Cached connections
	// are covered by the engine’s local address notifications.
	if err = route(nil, ""); err != nil {
		return err
	}
	if h.video != nil && os.Getenv("VETRA_MEDIA_FD") == "5" {
		if peer := mediaPeer(5); peer != nil {
			defer peer.Close()
			// A browser's first Initial triggers the real h3 probe. Do not
			// recursively open a second QUIC connection for the same DNS query.
			h.video.quic = func(context.Context, string, netip.Addr) edgeResult { return uncertain }
			go serveMedia(ctx, peer, o, func(mode string) { _ = route(nil, mode) })
		}
	}
	return h.serve(ctx, udp, tcp)
}

// A bounded set of workers handles one small question per connection. TCP is
// available for resolvers that retry a truncated UDP answer over a stream.
func (h *handler) serve(parent context.Context, udp net.PacketConn, tcp net.Listener) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	closeAll := context.AfterFunc(ctx, func() { _ = tcp.Close(); _ = udp.Close() })
	defer func() {
		cancel()
		if closeAll() {
			_ = tcp.Close()
			_ = udp.Close()
		}
	}()
	slots := make(chan struct{}, 32)
	go func() {
		defer cancel()
		for {
			conn, err := tcp.Accept()
			if err != nil {
				return
			}
			if peer, ok := conn.RemoteAddr().(*net.TCPAddr); !ok || !peer.IP.IsLoopback() {
				conn.Close()
				continue
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { conn.Close(); <-slots }()
					child, finish := context.WithTimeout(ctx, 5*time.Second)
					defer finish()
					deadline, _ := child.Deadline()
					if conn.SetDeadline(deadline) != nil {
						return
					}
					raw, err := readFrame(conn, 4096)
					if err != nil {
						return
					}
					if reply := h.answer(child, raw, true); len(reply) > 0 && len(reply) <= 65535 {
						header := binary.BigEndian.AppendUint16(nil, uint16(len(reply)))
						_, _ = conn.Write(append(header, reply...))
					}
				}()
			default:
				conn.Close()
			}
		}
	}()
	var buf [4097]byte
	for {
		n, addr, err := udp.ReadFrom(buf[:])
		if err != nil {
			if parent.Err() != nil {
				return nil
			}
			return io.ErrClosedPipe
		}
		peer, ok := addr.(*net.UDPAddr)
		if !ok || !peer.IP.IsLoopback() || n < 12 || n > 4096 {
			continue
		}
		select {
		case slots <- struct{}{}:
			packet := slices.Clone(buf[:n])
			go func() {
				defer func() { <-slots }()
				child, finish := context.WithTimeout(ctx, 5*time.Second)
				defer finish()
				reply := h.answer(child, packet, false)
				if len(reply) > 0 {
					_, _ = udp.WriteTo(reply, addr)
				}
			}()
		default:
		}
	}
}
