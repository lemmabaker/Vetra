package packet

import (
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"vetra/internal/core"
	"vetra/internal/delivery"
)

// Supplemental rules affect all users. Only take over a zone with a single,
// unambiguous default DNS path. Respect split DNS, custom ports, local proxies
// and per-interface resolvers. No resolver name or IP is logged.
func compatibleDNS(snapshot, device string, servers, domains []string, ownPort int) bool {
	if len(servers) == 0 || len(domains) == 0 || !deviceName.MatchString(device) {
		return false
	}
	for _, s := range servers {
		a, err := netip.ParseAddrPort(s)
		if err != nil || a.Port() != 53 || a.Addr().Unmap().IsLoopback() || a.Addr().IsUnspecified() || a.Addr().IsMulticast() {
			return false
		}
	}
	primary := false
	for _, section := range strings.Split(snapshot, "resolver #")[1:] {
		rawDomain := field(section, "domain")
		domain := strings.TrimSuffix(strings.ToLower(rawDomain), ".")
		port := field(section, "port")
		if ownPort >= 1024 && port == strconv.Itoa(ownPort) && field(section, "nameserver[0]") == "127.0.0.1" &&
			field(section, "nameserver[1]") == "" && slices.Contains(domains, domain) {
			continue
		}
		if rawDomain != "" {
			if domain == "" {
				return false
			}
			for _, want := range domains {
				if core.Matches(want, []string{domain}) || core.Matches(domain, []string{want}) {
					return false
				}
			}
			continue
		}
		if port != "" && port != "53" || field(section, "options") != "" {
			return false
		}
		if dev := field(section, "if_index"); dev != "" && !strings.HasSuffix(dev, "("+device+")") {
			return false
		}
		var native []string
		for i := 0; i <= 3; i++ {
			s := field(section, "nameserver["+strconv.Itoa(i)+"]")
			if s == "" {
				break
			}
			addr, err := netip.ParseAddr(s)
			if err != nil {
				return false
			}
			native = append(native, net.JoinHostPort(addr.String(), "53"))
		}
		if !slices.Equal(native, servers) {
			return false
		}
		if !strings.Contains(field(section, "flags"), "Scoped") {
			if primary {
				return false
			}
			primary = true
		}
	}
	return primary
}

// Recheck when installing the temporary key and throughout its lifetime.
// If the DNS configuration changes, close scutil instead of continuing to
// use the DNS servers of the previous network.
func dnsAllowed(device string, o delivery.Options, port int) bool {
	if !slices.Equal(o.Servers, delivery.SystemServers()) {
		return false
	}
	out, err := runCommand("", "/usr/sbin/scutil", "--dns")
	if err != nil || !compatibleDNS(out, device, o.Servers, o.Domains(), port) {
		return false
	}
	return port == 0 || scopeVisible(out, port, o.Domains())
}
