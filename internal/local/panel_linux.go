package local

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Linux is used by the unprivileged socket and UI tests only.
func pinPanel(pid int) Panel {
	if pid < 2 {
		return Panel{}
	}
	path := "/proc/" + strconv.Itoa(pid) + "/stat"
	info, err := os.Stat(path)
	if err != nil {
		return Panel{}
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return Panel{}
	}
	// The command field in parentheses can contain spaces and closing brackets.
	end := strings.LastIndexByte(string(body), ')')
	if end < 0 {
		return Panel{}
	}
	tail := strings.Fields(string(body[end+1:]))
	if len(tail) < 20 || tail[0] == "Z" {
		return Panel{}
	}
	start, err := strconv.ParseInt(tail[19], 10, 64)
	if err != nil {
		return Panel{}
	}
	return Panel{PID: pid, UID: int(info.Sys().(*syscall.Stat_t).Uid), Started: start}
}
