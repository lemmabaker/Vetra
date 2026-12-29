package local

import "os"

// Panel is tied to one OS process lifetime. It is not a bearer token. Socket
// credentials and the current process start time must match independently.
type Panel struct {
	PID     int
	UID     int
	Started int64
}

func (p Panel) Alive() bool {
	return p.PID > 1 && p.Started > 0 && pinPanel(p.PID) == p
}

func CurrentPanel() Panel { return pinPanel(os.Getpid()) }
