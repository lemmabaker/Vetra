package kick

import (
	"context"
	"encoding/base64"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublicChannelOnly(t *testing.T) {
	for in, want := range map[string]string{
		"": "https://kick.com/", "  ": "https://kick.com/", "Example-1": "https://kick.com/example-1",
		"  kick.com/Stream_1/ ":                      "https://kick.com/stream_1",
		"HTTPS://www.kick.com/Demo?ref=discard#drop": "https://kick.com/demo",
		"https://kick.com/Example?token=discard":     "https://kick.com/example",
	} {
		if got, e := StartURL(in); e != nil || got != want {
			t.Errorf("%q => %q (%v)", in, got, e)
		}
	}
	for _, bad := range []string{"-flags", "--load-extension=/tmp", "//kick.com/name", "https://example.net/u", "http://kick.com/demo", "https://sub.kick.com/demo", "web.kick.com/demo", (&url.URL{Scheme: "https", User: url.User("kick.com"), Host: "other.invalid", Path: "/channel"}).String(), (&url.URL{Scheme: "https", User: url.User("sample"), Host: "kick.com", Path: "/channel"}).String(), "https://kick.com./channel", "https://kick.com:80/channel", "https://kick.com/a/b", "https://kick.com/a%2fb", "https://kick.com/%61", "https://kick.com/%0d%0a", "../../", "https://kick.com//a", "login", "/settings", "settings", "auth", "oauth", "redirect", "https://kick.com/logout", "один", "a\nb", "a\\b", "x\x00", strings.Repeat("x", 41)} {
		if got, e := StartURL(bad); got != "" || e != ErrChannel {
			t.Errorf("accepted %q", bad)
		}
	}
}

// Exercise the exact program supplied to the browser. The Node process
// evaluates only the generated PAC function, without a browser or a network.
func TestPACDecisions(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is optional for browser policy tests")
	}
	const evaluate = `
const vm = require("node:vm");
const scope = process.argv[1];
const source = Buffer.from(process.argv[2], 'base64').toString('utf8');
const sandbox = vm.createContext(Object.create(null), {codeGeneration: {strings: false, wasm: false}});
vm.runInContext(source, sandbox, {timeout: 1000});
let cases = 0;
const hosts = ['kick.com','web.kick.com','static.kick.com','www.kick.com','player.kick.com',
  'kick.com.other.invalid','badweb.kick.com','127.0.0.1','other.invalid','web.kick.com.other.invalid'];
for (const h of hosts) {
  const selected = h === 'web.kick.com' || (h === 'kick.com' && scope === 'both');
  for (const host of [h, h+'.', h.toUpperCase()]) {
    for (const scheme of ['http','ws','https','wss']) {
      for (const port of ['',':443',':8443']) {
        const ok = ['https','wss'].includes(scheme) && port !== ':8443';
        const expected = selected ? (ok ? 'PROXY 127.0.0.1:51080' : 'PROXY blocked.invalid:443') : 'DIRECT';
        if (sandbox.FindProxyForURL(scheme+'://'+host+port+'/', host) !== expected) {
          throw Error('route mismatch for '+scheme+' '+host+port);
        }
        cases++;
      }
    }
  }
}
if (cases !== 360) throw Error('incomplete test');
`
	for name, policy := range map[string]scope{"api": apiOnly, "both": siteAndAPI} {
		var script string
		for _, flag := range args(51080, "/example", "https://kick.com/", policy) {
			if encoded, ok := strings.CutPrefix(flag, "--proxy-pac-url=data:application/x-ns-proxy-autoconfig;base64,"); ok {
				script = encoded
			}
		}
		if script == "" {
			t.Fatal("no browser policy")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		cmd := exec.CommandContext(ctx, node, "-e", evaluate, name, script)
		dir := t.TempDir()
		cmd.Env = privateEnv(dir, dir)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("%s: %v %s", name, err, out)
		}
	}
}

func TestSessionArguments(t *testing.T) {
	const landing = "https://kick.com/sample"
	for _, n := range []int{-1, 0, 1, 80, 443, 1024, 65536} {
		if args(n, "/example", landing, apiOnly) != nil {
			t.Fatal("port accepted", n)
		}
	}
	for _, url := range []string{"--proxy-server=invalid", "https://kick.com/a?extra=1", "https://kick.com/login", "file:///tmp", "https://other.invalid"} {
		if args(22222, "/example", url, apiOnly) != nil {
			t.Fatal("url accepted", url)
		}
	}
	if args(55555, "/example", landing, 99) != nil {
		t.Fatal("scope")
	}
	for _, route := range []scope{apiOnly, siteAndAPI} {
		a := args(53216, "/private/test dir", landing, route)
		if len(a) == 0 || a[len(a)-1] != landing {
			t.Fatal("arguments")
		}
		var pac, rules string
		for _, arg := range a {
			if raw, ok := strings.CutPrefix(arg, "--proxy-pac-url=data:application/x-ns-proxy-autoconfig;base64,"); ok {
				b, e := base64.StdEncoding.DecodeString(raw)
				if e != nil {
					t.Fatal(e)
				}
				pac = string(b)
			}
			if strings.HasPrefix(arg, "--host-resolver-rules=") {
				rules = arg
			}
			for _, bad := range []string{"ignore-certificate", "disable-web-security", "remote-debugging", "load-extension", "no-sandbox", "use-mock-keychain", "proxy-bypass", "password=", "--user-agent"} {
				if strings.Contains(arg, bad) {
					t.Fatal("unsafe browser flag")
				}
			}
		}
		if !strings.Contains(pac, "host===\"web.kick.com\"") || strings.Contains(pac, "host===\"kick.com\"") != (route == siteAndAPI) || !strings.Contains(pac, "return \"PROXY 127.0.0.1:53216\";") || strings.Count(pac, "DIRECT") != 1 || strings.Contains(pac, "*") || strings.Contains(pac, "; DIRECT") {
			t.Fatal("unexpected proxy policy")
		}
		for _, h := range []string{"web.kick.com", "web.kick.com."} {
			if !strings.Contains(rules, "MAP "+h+" ~NOTFOUND") {
				t.Fatal("DNS fallback")
			}
		}
		if strings.Contains(rules, "MAP kick.com ") != (route == siteAndAPI) {
			t.Fatal("site route mismatch")
		}
		full := " " + strings.Join(a, " ") + " "
		for _, required := range []string{"--incognito", "--user-data-dir=/private/test dir", "--disable-sync", "--disable-extensions", "--disable-quic"} {
			if !strings.Contains(full, " "+required+" ") {
				t.Fatal("missing", required)
			}
		}
	}
}

func TestReadySignal(t *testing.T) {
	for input, want := range map[string]int{
		"ready 1025\n": 1025, "ready 65535\n": 65535, "ready 00123\n": 0, "ready 123456\n": 0, "ready 80\n": 0, "ready +1234\n": 0,
		"ready 1234\nready 55000\n": 1234, "ready 0\n": 0, "debug\nready 11111\n": 0, "\n": 0, "ready 65536\n": 0, strings.Repeat("x", 500): 0,
	} {
		s := &readySignal{reply: make(chan int, 1)}
		for i := range input {
			if n, e := s.Write([]byte(input[i : i+1])); n != 1 || e != nil {
				t.Fatal("writer")
			}
		}
		select {
		case n := <-s.reply:
			if n != want {
				t.Fatalf("port %d want %d", n, want)
			}
		default:
			t.Fatal("missing status")
		}
		if len(s.buf) > 11 {
			t.Fatal("held child output")
		}
	}
}

func fixture(t *testing.T, body string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "example")
	if e := os.WriteFile(f, []byte("#!/bin/sh\n"+body+"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return f
}

const waitForInput = "dd bs=1 count=1 of=/dev/null 2>/dev/null || exit 9\n"
const waiting = waitForInput + "echo 'ready 56000'\nexec cat >/dev/null\n"

func TestRelayLifetime(t *testing.T) {
	t.Setenv("SESSION_SHOULD_NOT_ESCAPE", "private")
	exe := fixture(t, "[ -z \"$SESSION_SHOULD_NOT_ESCAPE\" ] || exit 20\n[ \"$1\" = '--vetra-kick-relay' ] || exit 10\n"+waiting)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	r, e := startRelay(ctx, exe, t.TempDir(), time.Second)
	if e != nil || r.port != 56000 {
		t.Fatal(e)
	}
	r.close()
	r.close()
	select {
	case <-r.done:
	default:
		t.Fatal("child still running")
	}
	for _, body := range []string{"exit 2", waitForInput + "echo 'ready 65536'\nexec cat >/dev/null", waitForInput + "exec cat >/dev/null"} {
		if a, err := startRelay(ctx, fixture(t, body), t.TempDir(), 150*time.Millisecond); a != nil || err != ErrRelay {
			t.Error("allowed malformed relay")
		}
	}
}

func TestIsolatedLifetime(t *testing.T) {
	root := t.TempDir()
	expectEmpty := func() {
		entries, e := os.ReadDir(root)
		if e != nil || len(entries) > 0 {
			t.Fatal("profile left behind")
		}
	}
	agent := fixture(t, waiting)
	fail := fixture(t, "exit 1")
	quick := fixture(t, "exit 0")
	live := fixture(t, "exec sleep 6")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	entered := 0
	start := func() { entered++ }
	test := func(child, app string) error {
		return isolated(ctx, root, child, app, "https://kick.com/sample", nil, start)
	}
	if test(fail, live) != ErrRelay || entered != 0 {
		t.Fatal("browser started before readiness")
	}
	expectEmpty()
	if test(fixture(t, waitForInput+"exit 3"), live) != ErrRoute || entered != 0 {
		t.Fatal("setup failure did not preserve the route error")
	}
	expectEmpty()
	if test(agent, quick) != nil || entered != 1 {
		t.Fatal("normal exit")
	}
	expectEmpty()
	if test(agent, fail) != ErrLaunch || entered != 2 {
		t.Fatal("browser failure")
	}
	expectEmpty()
	if test(fixture(t, waitForInput+"echo ready 34789; sleep .2; exit 2"), live) != ErrLost || entered != 3 {
		t.Fatal("browser remained open after relay failure")
	}
	expectEmpty()
	if test(fixture(t, waitForInput+"echo ready 34789; sleep .2; exit 4"), live) != ErrNoReply || entered != 4 {
		t.Fatal("browser was not closed on first response timeout")
	}
	expectEmpty()
	if e := isolated(ctx, root, agent, live, "https://kick.com/", nil, cancel); e != nil {
		t.Fatal(e)
	}
	expectEmpty()
	if ctx.Err() != context.Canceled {
		t.Fatal("session stalled")
	}
}

// A TLS failure is more informative than a later unreachable entry. Only the
// preflight may retry. Losing a ready relay must close the original session.
func TestSetupAttempts(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	for _, tc := range []struct {
		name, behavior string
		want           error
		attempts, runs int
	}{
		{"unavailable", "exit 2", ErrRelay, 3, 0},
		{"all entries stalled", "exit 5", ErrRelay, 5, 0},
		{"one stalled then TLS", "if test \"$n\" -eq 1; then exit 5; fi\nexit 3", ErrRoute, 4, 0},
		{"only TLS", "exit 3", ErrRoute, 3, 0},
		{"fifth ready", "if test \"$n\" -lt 5; then exit 5; fi\necho ready 53813\nexec cat >/dev/null", nil, 5, 1},
		{"first route failed", "if test \"$n\" -eq 1; then exit 3; fi\nexit 2", ErrRoute, 3, 0},
		{"second ready", "if test \"$n\" -lt 2; then exit 2; fi\necho ready 53813\nexec cat >/dev/null", nil, 2, 1},
		{"lost after start", "echo ready 53813\nsleep .2\nexit 2", ErrLost, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			agent := filepath.Join(dir, "agent")
			count := filepath.Join(dir, "count")
			script := "#!/bin/sh\nset -eu\n" + waitForInput +
				"file=${0%/*}/count\n" +
				"echo trial >> \"$file\"\nn=$(wc -l < \"$file\")\n" + tc.behavior + "\n"
			if err := os.WriteFile(agent, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			app := fixture(t, "exit 0")
			if tc.want == ErrLost {
				app = fixture(t, "exec sleep 5")
			}
			runs := 0
			current := 1
			retry := func(n int) {
				if n != current+1 || runs != 0 {
					t.Fatal("unexpected progress after browser launch or out of sequence")
				}
				current = n
			}
			err := isolated(ctx, root, agent, app, "https://kick.com/", retry, func() { runs++ })
			if current != tc.attempts {
				t.Fatal("wrong number of attempts shown")
			}
			actual, readErr := os.ReadFile(count)
			if readErr != nil || strings.Count(string(actual), "trial\n") != tc.attempts || runs != tc.runs || err != tc.want {
				t.Fatalf("unexpected attempts, started=%d err=%v read=%v", runs, err, readErr)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
				t.Fatal("temporary session remained")
			}
		})
	}
}
