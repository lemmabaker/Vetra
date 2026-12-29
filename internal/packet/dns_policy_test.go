package packet

import (
	"strings"
	"testing"
)

func TestSupplementalDNSDoesNotShadowManagedResolvers(t *testing.T) {
	defaults := "DNS configuration\nresolver #1\n search domain[0] : local\n nameserver[0] : 192.168.1.1\n if_index : 13 (en0)\n flags : Request A records\n"
	scoped := "\nDNS configuration (for scoped queries)\nresolver #1\n nameserver[0] : 192.168.1.1\n if_index : 13 (en0)\n flags : Scoped, Request A records\n"
	extra := "resolver #2\n domain : local\n options : mdns\nresolver #3\n domain : corporate.example\n nameserver[0] : 10.1.2.3\n"
	own := "resolver #4\n domain : twitch.tv\n nameserver[0] : 127.0.0.1\n port : 53055\n"
	servers := []string{"192.168.1.1:53"}
	names := []string{"twitch.tv", "images.example.com"}
	ok := func(dns string, port int) bool { return compatibleDNS(dns, "en0", servers, names, port) }
	if !ok(defaults, 0) || !ok(defaults+extra+scoped, 0) || !ok(defaults+extra+own+scoped, 53055) {
		t.Fatal("normal network rejected")
	}
	for _, bad := range []string{"", scoped, defaults + own, defaults + defaults, defaults + strings.Replace(scoped, "en0", "utun5", 1),
		strings.Replace(defaults, "192.168.1.1", "192.168.1.3", 1), defaults + " port : 5353\n", defaults + " options : tls\n",
		defaults + " nameserver[1] : 10.1.2.3\n", defaults + "resolver #2\n domain : .\n"} {
		if ok(bad, 0) {
			t.Fatal("accepted ambiguous resolver")
		}
	}
	for _, host := range []string{"example.com", "images.example.com.", "foo.images.example.com", "gql.TWITCH.tv", "twitch.tv", "tv"} {
		bad := defaults + strings.Replace(extra, "corporate.example", host, 1)
		if ok(bad, 0) || ok(bad+own, 53055) {
			t.Fatalf("overlap %s", host)
		}
	}
	if ok(defaults+own, 53056) {
		t.Fatal("claimed another service's resolver")
	}
	for _, loop := range []string{"127.0.0.1:53", "[::1]:53", "[::ffff:127.0.0.1]:53"} {
		if compatibleDNS(defaults, "en0", []string{loop}, names, 0) {
			t.Fatal("loopback resolver")
		}
	}
}
