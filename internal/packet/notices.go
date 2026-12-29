package packet

import (
	"bytes"
	"net/netip"
	"slices"
	"strings"

	"vetra/internal/core"
)

// Only exact, short IPv4 notices travel from the unprivileged engine to
// the existing direct table. Discard its other output without storing it.
// An expensive PF update must never delay forwarding on the packet loop.
type edgeNotices struct {
	out  chan<- netip.Addr
	line [32]byte
	n    int
	skip bool
}

func (w *edgeNotices) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		complete := i >= 0
		if !complete {
			i = len(p)
		}
		if i > len(w.line)-w.n {
			w.skip = true
		}
		if !w.skip {
			w.n += copy(w.line[w.n:], p[:i])
		}
		if !complete {
			break
		}
		if !w.skip {
			if s, ok := strings.CutPrefix(string(w.line[:w.n]), "VETRA4 "); ok {
				if ip, err := netip.ParseAddr(s); err == nil && core.PublicIPv4(ip) {
					select {
					case w.out <- ip:
					default:
					}
				}
			}
		}
		w.skip = false
		w.n = 0
		p = p[i+1:]
	}
	return total, nil
}

// The budget is across received messages, including duplicates. The channel
// lives exactly as long as one activation and is never closed by the writer.
func edgeBatch(first netip.Addr, input <-chan netip.Addr) []netip.Addr {
	batch := []netip.Addr{first}
	for range 63 {
		select {
		case ip, open := <-input:
			if !open {
				return batch
			}
			if !slices.Contains(batch, ip) {
				batch = append(batch, ip)
			}
		default:
			return batch
		}
	}
	return batch
}
