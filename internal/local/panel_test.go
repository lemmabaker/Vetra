package local

import (
	"os"
	"os/exec"
	"testing"
)

func TestPanelLifetime(t *testing.T) {
	self := CurrentPanel()
	if self.PID != os.Getpid() || self.UID != os.Geteuid() || !self.Alive() {
		t.Fatal("unable to bind current process")
	}
	changed := self
	changed.Started++
	if changed.Alive() {
		t.Fatal("reused pid")
	}
	changed = self
	changed.UID++
	if changed.Alive() {
		t.Fatal("wrong owner")
	}
	cmd := exec.Command("/bin/sleep", "15")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child := pinPanel(cmd.Process.Pid)
	alive := child.Alive()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if !alive || child.Alive() {
		t.Fatal("did not detect panel exit")
	}
}
