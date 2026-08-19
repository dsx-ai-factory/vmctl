package qemu

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type osProcess struct{}

func WaitForExit(ctx context.Context, pidFile string) error {
	return osProcess{}.Wait(ctx, pidFile)
}

func ProcessAlive(pidFile string) bool { return osProcess{}.Alive(pidFile) }

func (osProcess) Alive(pidFile string) bool {
	pid, err := readPID(pidFile)
	return err == nil && processMatches(pid, pidFile)
}

func (osProcess) Wait(ctx context.Context, pidFile string) error {
	pid, err := readPID(pidFile)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !processMatches(pid, pidFile) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for QEMU process %d: %w", pid, ctx.Err())
		case <-ticker.C:
		}
	}
}

func readPID(pidFile string) (int, error) {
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

func processMatches(pid int, pidFile string) bool {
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
