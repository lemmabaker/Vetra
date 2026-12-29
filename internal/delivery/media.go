package delivery

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"os"
	"time"

	"vetra/internal/core"
)

// The private datagram channel carries a one-use request ID, the peer already
// chosen by the player and its media hostname. No browser payload crosses it.
// A reply contains that same ID and an ephemeral local port, or zero to keep
// the ordinary rule. The engine can never change the remote address or port.
const (
	mediaRequestLimit = 96
	mediaFlows        = 4
	mediaAttempts     = 10
	mediaTimeout      = 1150 * time.Millisecond
)

func mediaPeer(fd uintptr) *net.UnixConn {
	f := os.NewFile(fd, "media")
	if f == nil {
		return nil
	}
	defer f.Close()
	c, err := net.FileConn(f)
	if err != nil {
		return nil
	}
	peer, ok := c.(*net.UnixConn)
	if !ok || peer.LocalAddr() == nil || peer.LocalAddr().Network() != "unixgram" || peer.RemoteAddr() == nil {
		c.Close()
		return nil
	}
	return peer
}

type mediaQuery struct {
	id     uint32
	remote netip.Addr
	host   string
}

func parseMedia(data []byte, o Options) (mediaQuery, bool) {
	if !o.YouTube || len(data) < 10 || len(data) > mediaRequestLimit || data[0] != 'Q' {
		return mediaQuery{}, false
	}
	req := mediaQuery{binary.BigEndian.Uint32(data[1:5]), netip.AddrFrom4([4]byte(data[5:9])), string(data[9:])}
	return req, req.id != 0 && core.PublicIPv4(req.remote) && videoName.MatchString(req.host) && !o.videoExcluded(req.host)
}

// A fresh QUIC handshake tests only the original target. The port is released
// before it is offered to the engine. Binding can fail and must always fall
// back to the original path. Never try to steal a port via SO_REUSEPORT.
func probeMediaPort(ctx context.Context, q mediaQuery) uint16 {
	if ctx.Err() != nil {
		return 0
	}
	dst := netip.AddrPortFrom(q.remote, 443)
	s, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(dst))
	if err != nil {
		return 0
	}
	defer s.Close()
	port := s.LocalAddr().(*net.UDPAddr).AddrPort().Port()
	if port < 49152 || verifyQUICSocket(ctx, q.host, dst, s) != verified || ctx.Err() != nil {
		return 0
	}
	return port
}

type mediaAttempt func(context.Context, mediaQuery) uint16

// Most servers succeed on the first attempt. Stagger subsequent trials and
// cancel the rest as soon as one authenticated endpoint responds. This never
// duplicates or retries a player's request and never moves a live connection.
func chooseMediaPort(parent context.Context, q mediaQuery, try mediaAttempt, spacing time.Duration) uint16 {
	ctx, cancel := context.WithTimeout(parent, mediaTimeout)
	defer cancel()
	replies := make(chan uint16, mediaAttempts)
	timer := time.NewTimer(0)
	defer timer.Stop()
	started, inFlight := 0, 0
	for started < mediaAttempts || inFlight > 0 {
		select {
		case <-ctx.Done():
			return 0
		case <-timer.C:
			if ctx.Err() != nil {
				return 0
			}
			if inFlight < 3 {
				started++
				inFlight++
				go func() {
					attempt, end := context.WithTimeout(ctx, 300*time.Millisecond)
					defer end()
					replies <- try(attempt, q)
				}()
			}
			if started < mediaAttempts {
				timer.Reset(spacing)
			}
		case port := <-replies:
			inFlight--
			if port >= 49152 && ctx.Err() == nil {
				return port
			}
		}
	}
	return 0
}

func serveMedia(parent context.Context, peer *net.UnixConn, o Options, notify func(string)) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer context.AfterFunc(ctx, func() { peer.Close() })()
	if _, err := peer.Write([]byte{'V', 'M', 1}); err != nil {
		return
	}
	send := func(id uint32, port uint16) bool {
		if ctx.Err() != nil {
			return false
		}
		reply := [7]byte{'R'}
		binary.BigEndian.PutUint32(reply[1:5], id)
		binary.BigEndian.PutUint16(reply[5:7], port)
		_ = peer.SetWriteDeadline(time.Now().Add(80 * time.Millisecond))
		_, err := peer.Write(reply[:])
		return err == nil
	}
	slots := make(chan struct{}, mediaFlows)
	var data [mediaRequestLimit + 1]byte
	// Limit retries even if an application opens many identically named flows.
	tokens := 12
	next := time.Now().Add(5 * time.Second)
	for {
		n, err := peer.Read(data[:])
		if err != nil {
			return
		}
		q, ok := parseMedia(data[:n], o)
		if !ok {
			if n >= 5 && data[0] == 'Q' {
				send(binary.BigEndian.Uint32(data[1:5]), 0)
			}
			continue
		}
		if now := time.Now(); !now.Before(next) {
			tokens = 12
			next = now.Add(5 * time.Second)
		}
		if tokens == 0 {
			send(q.id, 0)
			continue
		}
		select {
		case slots <- struct{}{}:
			tokens--
			go func(q mediaQuery) {
				defer func() { <-slots }()
				port := chooseMediaPort(ctx, q, probeMediaPort, 100*time.Millisecond)
				if send(q.id, port) && notify != nil {
					mode := VideoReady
					if port == 0 {
						mode = VideoUnknown
					}
					notify(mode)
				}
			}(q)
		default:
			send(q.id, 0)
		}
	}
}
