package packet

import (
	"encoding/binary"
	"golang.org/x/sys/unix"
	"testing"
)

func TestDarwinRouteClassification(t *testing.T) {
	for _, test := range []struct {
		typ    byte
		flags  uint32
		notify bool
	}{
		{unix.RTM_GET, 0, false},
		{unix.RTM_IFINFO, 0, true},
		{unix.RTM_NEWADDR, 0, true},
		{unix.RTM_DELADDR, 0, true},
		{unix.RTM_ADD, unix.RTF_GATEWAY, true},
		{unix.RTM_DELETE, unix.RTF_LLINFO, false},
		{unix.RTM_CHANGE, unix.RTF_HOST, false},
	} {
		message := make([]byte, 20)
		message[2] = unix.RTM_VERSION
		message[3] = test.typ
		binary.NativeEndian.PutUint32(message[8:], test.flags)
		if routeEvent(message) != test.notify {
			t.Error(test)
		}
	}
	if routeEvent(nil) {
		t.Error("empty event")
	}
}
