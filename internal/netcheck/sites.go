package netcheck

import (
	"context"
	"crypto/tls"
	"net"
	"net/netip"
	"time"

	"vetra/internal/core"
)

func publicIPv4(ip netip.Addr) bool { return core.PublicIPv4(ip) }

type lookup func(context.Context, string, string) ([]netip.Addr, error)
type dialTCP func(context.Context, string, string) (net.Conn, error)

// Opt-in only. Resolve once and connect to a vetted address on the standard
// TLS port. Never follow redirects, send a page request or bypass verification.
func site(ctx context.Context, host string, resolve lookup, dial dialTCP) (result core.Check) {
	result.ID = "site:" + host
	start := time.Now()
	defer func() { result.MS = max(1, int(time.Since(start).Milliseconds())) }()
	results, err := resolve(ctx, "ip4", host+".")
	if err != nil {
		result.Issue = issue(err)
		return
	}
	var ip netip.Addr
	for _, answer := range results {
		if publicIPv4(answer) {
			ip = answer
			break
		}
	}
	if !ip.IsValid() {
		result.Ignored = true
		result.Issue = "private"
		return
	}
	conn, err := dial(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
	if err != nil {
		result.Issue = issue(err)
		return
	}
	defer conn.Close()
	// Use the original name both for SNI and normal certificate validation.
	client := tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}})
	if err = client.HandshakeContext(ctx); err != nil {
		result.Issue = issue(err)
		return
	}
	result.OK = true
	return
}

// Resolve each fixed diagnostic/DoH destination exactly once, then dial
// vetted addresses directly. TLS still verifies the original DNS name.
func PublicDialer(dial dialTCP) dialTCP {
	return publicDialer(net.DefaultResolver.LookupNetIP, dial)
}

func publicDialer(resolve lookup, dial dialTCP) dialTCP {
	return func(ctx context.Context, _, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || port != "443" {
			return nil, net.InvalidAddrError("invalid HTTPS endpoint")
		}
		names, err := core.Domains([]string{host})
		if err != nil || len(names) != 1 || names[0] != host {
			return nil, net.InvalidAddrError("invalid HTTPS name")
		}
		ips, err := resolve(ctx, "ip4", host+".")
		if err != nil {
			return nil, err
		}
		err = net.InvalidAddrError("no public IPv4 address")
		attempts := 0
		for _, ip := range ips {
			if !publicIPv4(ip) {
				continue
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var c net.Conn
			c, err = dial(ctx, "tcp4", net.JoinHostPort(ip.String(), "443"))
			if err == nil {
				return c, nil
			}
			attempts++
			if attempts == 3 {
				break
			}
		}
		return nil, err
	}
}
