package qemuprocess

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

var ErrInvalidPIDFile = errors.New("invalid QEMU PID file")

func ReadPID(pidFile string) (int, error) {
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid < 1 {
		return 0, fmt.Errorf("%w: %s", ErrInvalidPIDFile, pidFile)
	}
	return pid, nil
}

// Alive reports whether pidFile identifies a live QEMU process that was
// launched with that exact PID-file path. A merely live or reused PID is not
// enough to establish runtime identity.
func Alive(pidFile string) bool {
	pid, err := ReadPID(pidFile)
	return err == nil && Matches(pid, pidFile)
}

func Matches(pid int, pidFile string) bool {
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	commandLine, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return false
	}
	arguments := bytes.Split(bytes.TrimSuffix(commandLine, []byte{0}), []byte{0})
	if len(arguments) == 0 || !strings.Contains(string(arguments[0]), "qemu-system-") {
		return false
	}
	for index := 0; index+1 < len(arguments); index++ {
		if string(arguments[index]) == "-pidfile" && string(arguments[index+1]) == pidFile {
			return true
		}
	}
	return false
}
