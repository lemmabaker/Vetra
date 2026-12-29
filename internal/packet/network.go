package packet

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Local addresses are only held while evaluating the current path. A salted
// one-way network key is all that goes into the preference file.
type Network struct {
	Device  string
	Gateway string
	Router  string
	Local   string
	Source  string
	Pause   string
}

func (n Network) Ready() bool { return n.Pause == "" && n.valid() }

var deviceName = regexp.MustCompile(`^en[0-9]{1,4}$`)
var tunnelName = regexp.MustCompile(`^utun[0-9]{1,3}$`)

func ipv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4() && !a.IsUnspecified() && !a.IsLoopback() && !a.IsMulticast()
}
func (n Network) valid() bool {
	mac, err := net.ParseMAC(n.Router)
	local, localErr := netip.ParsePrefix(n.Local)
	return err == nil && len(mac) == 6 && mac[0]&1 == 0 && !bytes.Equal(mac, make([]byte, 6)) &&
		deviceName.MatchString(n.Device) && ipv4(n.Gateway) && localErr == nil && local.Addr().Is4() && local.Bits() >= 8 && local.Bits() <= 32
}
func field(output, key string) string {
	for l := range strings.SplitSeq(output, "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
func normalMAC(arp string) string {
	f := strings.Fields(arp)
	at := slices.Index(f, "at")
	if at < 0 || at+1 >= len(f) {
		return ""
	}
	parts := strings.Split(f[at+1], ":")
	if len(parts) != 6 {
		return ""
	}
	for i, part := range parts {
		if len(part) < 1 || len(part) > 2 {
			return ""
		}
		n, err := strconv.ParseUint(part, 16, 8)
		if err != nil {
			return ""
		}
		parts[i] = fmt.Sprintf("%02x", n)
	}
	return strings.Join(parts, ":")
}
func routerMAC(output, gateway, device string) string {
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		at, on := slices.Index(fields, "at"), slices.Index(fields, "on")
		if at < 1 || on < at+2 || on+1 >= len(fields) || fields[on+1] != device {
			continue
		}
		ip := strings.Trim(fields[at-1], "()")
		if ip != gateway {
			continue
		}
		if address := normalMAC(line); address != "" {
			return address
		}
	}
	return ""
}
func runCommand(input string, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=C", "LC_ALL=C"}
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	output, err := cmd.CombinedOutput()
	return string(output), err
}
func getRoute(dest string) string {
	out, _ := runCommand("", "/sbin/route", "-n", "get", dest)
	return out
}

func Discover() Network {
	route := getRoute("default")
	n := Network{Device: field(route, "interface"), Gateway: field(route, "gateway")}
	if n.Device == "" {
		return Network{Pause: "Нет подключения к сети. Жду доступный маршрут."}
	}
	if !deviceName.MatchString(n.Device) {
		return Network{Pause: "Активен VPN или другой интерфейс. Жду Wi-Fi или Ethernet."}
	}
	if !ipv4(n.Gateway) {
		return Network{Pause: "Нет подходящего шлюза IPv4."}
	}
	// Reading routes does not contact these hosts. Check both halves of a
	// typical VPN split default, even with an unchanged physical default.
	for _, dest := range []string{"34.0.0.1", "172.217.0.1"} {
		path := getRoute(dest)
		dev, via := field(path, "interface"), field(path, "gateway")
		if dev != n.Device || (ipv4(via) && via != n.Gateway) {
			return Network{Pause: "Маршрут изменён VPN или сетью. Перехват приостановлен."}
		}
	}
	itf, err := net.InterfaceByName(n.Device)
	if err != nil || itf.Flags&net.FlagUp == 0 {
		return Network{Pause: "Интерфейс недоступен. Жду подключения."}
	}
	if len(itf.HardwareAddr) != 6 {
		return Network{Pause: "Интерфейс не поддерживает отправку Ethernet-кадров."}
	}
	// Refresh the BPF sender if Wi-Fi privacy rotation changed our address.
	// The local MAC is neither persisted nor sent to the GUI.
	n.Source = itf.HardwareAddr.String()
	addrs, _ := itf.Addrs()
	for _, addr := range addrs {
		p, e := netip.ParsePrefix(addr.String())
		if e == nil && p.Addr().Is4() && !p.Addr().IsLinkLocalUnicast() {
			n.Local = p.String()
			if p.Contains(netip.MustParseAddr(n.Gateway)) {
				break
			}
		}
	}
	arp, _ := runCommand("", "/usr/sbin/arp", "-n", n.Gateway)
	n.Router = routerMAC(arp, n.Gateway, n.Device)
	if n.Router == "" {
		_, _ = runCommand("", "/sbin/ping", "-c", "1", "-t", "1", n.Gateway)
		arp, _ = runCommand("", "/usr/sbin/arp", "-n", n.Gateway)
		n.Router = routerMAC(arp, n.Gateway, n.Device)
	}
	if n.Router == "" {
		arp, _ = runCommand("", "/usr/sbin/arp", "-n", "-a", "-i", n.Device)
		n.Router = routerMAC(arp, n.Gateway, n.Device)
	}
	if !n.valid() {
		return Network{Pause: "Шлюз ещё не отвечает. Повторю автоматически."}
	}
	return n
}

const anchor = "com.apple/org.vetra.community"
const skipAddresses = "0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.0.0.0/24, 192.0.2.0/24, 192.168.0.0/16, 198.18.0.0/15, 198.51.100.0/24, 203.0.113.0/24, 224.0.0.0/4, 240.0.0.0/4, 1.1.1.1, 1.0.0.1, 8.8.8.8, 8.8.4.4, 9.9.9.9, 149.112.112.112, 94.140.14.14, 94.140.15.15, 77.88.8.8, 77.88.8.1, 208.67.222.222, 208.67.220.220, 45.90.28.0/24, 45.90.30.0/24"

func rules(n Network, tunnel string, owner int, voice bool) (string, error) {
	if !n.Ready() || !tunnelName.MatchString(tunnel) || owner < 501 || owner > 2147483647 {
		return "", errors.New("invalid interface or local account")
	}
	udp := "443"
	if voice {
		udp += ", 19294:19344, 50000:50100"
	}
	bypass := staticBypass(n)
	return fmt.Sprintf("table <vetrasafe> { %s }\n"+
		"pass out quick on %s route-to (%s 10.254.249.2) inet proto tcp from any to ! <vetrasafe> port { 80, 443, 2053, 2083, 2087, 2096, 8443 } user %d no state\n"+
		"pass out quick on %s route-to (%s 10.254.249.2) inet proto udp from any to ! <vetrasafe> port { %s } user %d no state\n",
		bypass, n.Device, tunnel, owner, n.Device, tunnel, udp, owner), nil
}
