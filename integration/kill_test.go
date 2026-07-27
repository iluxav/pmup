package integration

import "syscall"

// killGroup9 SIGKILLs a supervisor and its whole process group.
func killGroup9(pid int) {
	syscall.Kill(-pid, syscall.SIGKILL)
	syscall.Kill(pid, syscall.SIGKILL)
}
