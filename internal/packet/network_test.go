package packet

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vetra/internal/core"
)

func validNetwork() Network {
	return Network{Device: "en0", Router: "02:11:12:ab:cd:00", Gateway: "192.168.9.1", Local: "192.168.9.30/24"}
}
func TestMacNetworkParsing(t *testing.T) {
	raw := "   route to: default\n   gateway: 192.168.9.1\n interface: en0\n flags: <UP,GATEWAY,DONE,STATIC,PRCLONING,GLOBAL>\n"
	if field(raw, "gateway") != "192.168.9.1" || field(raw, "interface") != "en0" || field(raw, "if") != "" {
		t.Fatal("route fields")
	}
	if normalMAC("? (192.168.9.1) at 2:11:12:Ab:cD:0 on en0 ifscope [ethernet]") != "02:11:12:ab:cd:00" {
		t.Fatal("unpadded BSD ARP")
	}
	for _, bad := range []string{"? (192.168.9.1) at (incomplete) on en0", "at 01:2:03:04:05", "at 01:22:33:44:55:gg", "at 01:002:03:04:05:06", "no entry"} {
		if normalMAC(bad) != "" {
			t.Fatal(bad)
		}
	}
	n := validNetwork()
	if !n.Ready() {
		t.Fatal(n)
	}
	for _, invalid := range []func(*Network){func(v *Network) { v.Pause = "VPN" }, func(v *Network) { v.Gateway = "127.0.0.1" }, func(v *Network) { v.Gateway = "::1" }, func(v *Network) { v.Local = "::1/128" }, func(v *Network) { v.Local = "8.0.0.1/1" }, func(v *Network) { v.Device = "utun5" }, func(v *Network) { v.Device = "en0\npass all" }, func(v *Network) { v.Router = "ff:ff:ff:ff:ff:ff" }, func(v *Network) { v.Router = "00:00:00:00:00:00" }} {
		test := n
		invalid(&test)
		if _, err := rules(test, "utun86", 501, true); err == nil {
			t.Errorf("accepted %+v", test)
		}
	}
}
func TestOwnerScopedRules(t *testing.T) {
	n := validNetwork()
	for _, voice := range []bool{false, true} {
		spec, err := rules(n, "utun87", 502, voice)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(spec, "route-to (utun87 10.254.249.2) inet proto") != 2 || strings.Count(spec, "quick on en0") != 2 || strings.Count(spec, "user 502 no state") != 2 || strings.Count(spec, "to ! <vetrasafe>") != 2 {
			t.Fatal(spec)
		}
		for _, required := range []string{"127.0.0.0/8", "10.0.0.0/8", "192.168.0.0/16", "100.64.0.0/10", "224.0.0.0/4", "table <vetrasafe> {", "1.1.1.1", "8.8.8.8"} {
			if !strings.Contains(spec, required) {
				t.Error(required)
			}
		}
		if strings.Contains(spec, "50000:50100") != voice || strings.Contains(spec, "19294:19344") != voice {
			t.Fatal("voice switch")
		}
	}
	for _, bad := range []string{"", "utun", "utun0011", "utun8 \npass all", "en2"} {
		if _, err := rules(n, bad, 501, true); err == nil {
			t.Fatal(bad)
		}
	}
	if _, err := rules(n, "utun87", 0, true); err == nil {
		t.Fatal("captured root")
	}
	n.Local = "11.12.13.14/24"
	spec, err := rules(n, "utun87", 501, false)
	if err != nil || !strings.Contains(spec, "11.12.13.0/24") {
		t.Fatal("public LAN not excluded")
	}
}
func TestEmbeddedAssetsAndAtomicLists(t *testing.T) {
	base := t.TempDir()
	if err := extractAssets(base); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"lua/zapret-lib.lua", "lua/zapret-antidpi.lua", "lua/blobs.lua", "bin/ACTIVE_DISCORD_UDP.bin", "lists/list-general.txt", "lists/list-google.txt", "lists/ipset-all.txt"} {
		st, err := os.Lstat(filepath.Join(base, rel))
		if err != nil || !st.Mode().IsRegular() || st.Size() < 8 || st.Mode().Perm()&0022 != 0 || st.Mode().Perm()&0111 != 0 {
			t.Fatal("bad payload", rel, err)
		}
	}
	c := core.Defaults()
	c.Include = []string{"Example.ORG.", "example.org", "test.example"}
	c.Exclude = []string{"notes.example.org"}
	if err := WriteLists(base, c); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(base, "lists/list-general-user.txt"))
	if err != nil || string(data) != "example.org\ntest.example\n" {
		t.Fatal(string(data), err)
	}
	c.Include = []string{"example.org\n--debug=1"}
	if err := WriteLists(base, c); err == nil {
		t.Fatal("arbitrary lines")
	}
	again, _ := os.ReadFile(filepath.Join(base, "lists/list-general-user.txt"))
	if string(again) != string(data) {
		t.Fatal("invalid update replaced good file")
	}
	external := filepath.Join(base, "outside")
	_ = os.WriteFile(external, []byte("original"), 0600)
	name := filepath.Join(base, "test")
	if err := os.Symlink(external, name); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(name, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	x, _ := os.ReadFile(external)
	if string(x) != "original" {
		t.Fatal("followed symlink")
	}
}
func TestExtractRejectsUnexpectedDirectory(t *testing.T) {
	base := t.TempDir()
	other := t.TempDir()
	if err := os.Symlink(other, filepath.Join(base, "bin")); err != nil {
		t.Fatal(err)
	}
	if err := extractAssets(base); err == nil {
		t.Fatal("followed directory symlink")
	}
	rows, err := os.ReadDir(other)
	if err != nil || len(rows) != 0 {
		t.Fatal("unexpected write", err)
	}
}

func TestSourceTreeHasNoExecutable(t *testing.T) {
	if len(embeddedEngine) > 1024 {
		t.Skip("release build with an embedded engine")
	}
	base := t.TempDir()
	if Extract(base) == nil {
		t.Fatal("executed an unbuilt placeholder")
	}
	if entries, err := os.ReadDir(base); err != nil || len(entries) != 0 {
		t.Fatal("unexpected output", err)
	}
}

func TestPrivateDomains(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "lists"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := WriteLists(root, core.Defaults()); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "lists/list-general-user.txt")
	if mode, err := os.Stat(file); err != nil || mode.Mode().Perm() != 0600 {
		t.Fatal("non-private user domains", err)
	}
	if err := os.Chmod(file, 0640); err != nil {
		t.Fatal(err)
	}
	if err := WriteLists(root, core.Defaults()); err != nil {
		t.Fatal(err)
	}
	if mode, err := os.Stat(file); err != nil || mode.Mode().Perm() != 0600 {
		t.Fatal("old group access remained", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "lists/list-exclude-user.txt"), file); err != nil {
		t.Fatal(err)
	}
	if err := WriteLists(root, core.Defaults()); err == nil {
		t.Fatal("symlink accepted")
	}
}

func TestRouterBoundToActiveInterface(t *testing.T) {
	table := "? (192.168.1.1) at 2:aa:bc:de:f:1 on en1 ifscope [ethernet]\n? (192.168.1.20) at 2:aa:01:de:c:2 on en0 ifscope [ethernet]\n? (192.168.1.1) at 2:11:12:ab:cd:0 on en0 ifscope [ethernet]\n"
	if got := routerMAC(table, "192.168.1.1", "en0"); got != "02:11:12:ab:cd:00" {
		t.Fatal(got)
	}
	if got := routerMAC(table, "192.168.1.1", "en4"); got != "" {
		t.Fatal(got)
	}
	if got := routerMAC(table, "192.168.1.12", "en0"); got != "" {
		t.Fatal(got)
	}
}
