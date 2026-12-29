package local

import "golang.org/x/sys/unix"

func pinPanel(pid int) Panel {
	if pid < 2 || int64(pid) > 2147483647 {
		return Panel{}
	}
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k == nil || int(k.Proc.P_pid) != pid || k.Proc.P_stat == 5 {
		return Panel{}
	}
	birth := k.Proc.P_starttime
	return Panel{PID: pid, UID: int(k.Eproc.Ucred.Uid), Started: int64(birth.Sec)*1_000_000 + int64(birth.Usec)}
}
