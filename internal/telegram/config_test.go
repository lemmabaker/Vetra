package telegram

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"net/netip"
	"net/url"
	"strconv"
	"testing"
)

func baseConfig() Config {
	return Config{Host: "relay.example.org", Port: 22, User: "test_relay", Method: LoginPassword, LocalPort: 17890}
}
func TestValidateConfig(t *testing.T) {
	for in, want := range map[string]string{
		" RELAY.Example.org ": "relay.example.org:22", "192.0.2.15": "192.0.2.15:22", "[2001:db8::1]": "[2001:db8::1]:22", "::ffff:192.0.2.15": "192.0.2.15:22",
	} {
		c := baseConfig()
		c.Host = in
		if got, err := c.Validate(); err != nil || got.Address() != want {
			t.Errorf("valid address %q rejected", in)
		}
	}
	for _, host := range []string{"", "localhost", "sub.localhost", "example.org:2222", "http://example.org", "bad/.example", "-oProxyCommand=x", "relay.example.org\nflag", "[127.0.0.1]", "::ffff:127.0.0.1", "127.1", "127.0.1.1", "[::1]", "fe80::1%link", "169.254.169.254", "0.0.0.0", "ff02::1", "224.0.0.1", "unknown.", "bad..example", "bad-.test", "999.10.0.1"} {
		c := baseConfig()
		c.Host = host
		if _, err := c.Validate(); err == nil {
			t.Errorf("invalid host accepted: %q", host)
		}
	}
	for _, edit := range []func(*Config){
		func(c *Config) { c.Port = -1 }, func(c *Config) { c.Port = 65536 }, func(c *Config) { c.LocalPort = 80 }, func(c *Config) { c.LocalPort = 65536 },
		func(c *Config) { c.User = "" }, func(c *Config) { c.User = "-option" }, func(c *Config) { c.User = "test/dir" }, func(c *Config) { c.Method = "cmd" },
	} {
		c := baseConfig()
		edit(&c)
		if _, err := c.Validate(); err == nil {
			t.Error("invalid option accepted")
		}
	}
}

func TestProfileAndNativeLink(t *testing.T) {
	c := baseConfig()
	p := newProfile(c, nil)
	if p.Valid() {
		t.Fatal("unconfirmed fingerprint")
	}
	p.Fingerprint = "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	if !p.Valid() {
		t.Fatal("confirmed profile rejected")
	}
	for _, edit := range []func(*Profile){
		func(x *Profile) { x.Fingerprint = "SHA256:short" }, func(x *Profile) { x.Fingerprint = "MD5:old" }, func(x *Profile) { x.LocalSecret = "weak" },
		func(x *Profile) { x.Server.Host = "INVALID" }, func(x *Profile) { x.Server.Port = 0 },
	} {
		broken := p
		edit(&broken)
		if broken.Valid() {
			t.Error("invalid saved profile accepted")
		}
	}
	if q := newProfile(c, &p); q != p {
		t.Error("reconnect changed credentials")
	}
	c.Method = LoginAgent
	if q := newProfile(c, &p); q.LocalSecret != p.LocalSecret || q.Fingerprint != p.Fingerprint {
		t.Error("method change lost endpoint or trust")
	}
	for _, edit := range []func(*Config){func(c *Config) { c.User = "other" }, func(c *Config) { c.LocalPort++ }} {
		other := c
		edit(&other)
		if q := newProfile(other, &p); q.LocalSecret == p.LocalSecret || q.Fingerprint != p.Fingerprint {
			t.Error("local credentials crossed users or ports")
		}
	}
	c.Port++
	if q := newProfile(c, &p); q.Fingerprint != "" || q.LocalSecret == p.LocalSecret {
		t.Fatal("trust crossed SSH endpoints")
	}
	e := Endpoint{Port: p.Server.LocalPort, Secret: p.LocalSecret}
	u, err := url.Parse(e.Link())
	if err != nil || u.Scheme != "tg" || u.Host != "socks" || u.User != nil || u.Path != "" || u.Fragment != "" {
		t.Fatal("unexpected link")
	}
	v := u.Query()
	if len(v) != 4 || v.Get("server") != "127.0.0.1" || v.Get("user") != LocalUser || v.Get("pass") != p.LocalSecret || v.Get("port") != strconv.Itoa(e.Port) {
		t.Fatal("wrong native link parameters")
	}
}

func request(ip string, port uint16, kind byte) []byte {
	data := []byte{5, 1, 0, kind}
	if kind == 3 {
		data = append(data, byte(len(ip)))
		data = append(data, ip...)
	} else {
		data = append(data, netip.MustParseAddr(ip).AsSlice()...)
	}
	return binary.BigEndian.AppendUint16(data, port)
}

func TestSOCKSDestinations(t *testing.T) {
	for _, test := range []struct {
		host       string
		port       uint16
		kind, code byte
	}{
		{"149.154.167.51", 443, 1, 0}, {"149.154.175.50", 80, 3, 0}, {"2001:b28:f23d::a", 5222, 4, 0}, {"::ffff:149.154.167.51", 443, 4, 0},
		{"91.108.16.80", 5222, 1, 0}, {"91.108.4.10", 80, 1, 0}, {"149.154.176.1", 443, 1, 2}, {"91.108.24.0", 443, 1, 2},
		{"149.154.167.51", 22, 1, 2}, {"149.154.167.51", 0, 1, 2}, {"127.0.0.1", 443, 1, 2}, {"169.254.169.254", 80, 1, 2}, {"10.0.0.5", 443, 1, 2},
		{"example.org", 443, 3, 2}, {"telegram.org", 443, 3, 2}, {"2001:db8::1", 443, 4, 2}, {"2001:b28:f23d::a%zone", 443, 3, 2},
	} {
		addr, code := destination(bytes.NewReader(request(test.host, test.port, test.kind)))
		if code != test.code || addr.IsValid() != (code == 0) {
			t.Errorf("unexpected SOCKS result for %q port %d", test.host, test.port)
		}
	}
	for _, input := range [][]byte{{}, {4, 1, 0, 1}, {5, 1, 0, 1, 1}, {5, 1, 0, 3, 0}, {5, 1, 0, 17}, {5, 1, 9, 1}, {5, 2, 0, 1}, {5, 3, 0, 1}} {
		if addr, code := destination(bytes.NewReader(input)); code == 0 || addr.IsValid() {
			t.Fatal("accepted malformed, BIND or UDP request")
		}
	}
}

func FuzzSOCKSRequest(f *testing.F) {
	f.Add(request("149.154.167.51", 443, 1))
	f.Add(request("2001:b28:f23f::1", 80, 4))
	f.Add(request("example.org", 443, 3))
	f.Add([]byte{5, 3, 0, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		addr, code := destination(bytes.NewReader(data))
		if code == 0 && (len(data) < 7 || data[0] != 5 || data[1] != 1 || data[2] != 0 || !allowed(addr.Addr(), addr.Port())) {
			t.Fatal("invalid destination accepted")
		}
		if code != 0 && addr.IsValid() {
			t.Fatal("error retained destination")
		}
	})
}

func TestIndependentSecrets(t *testing.T) {
	if !secretText.MatchString(rand.Text()) {
		t.Fatal("local password format differs from generator")
	}
}
