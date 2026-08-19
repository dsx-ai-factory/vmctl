package probe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"time"

	"github.com/awrenn/vm/internal/domain"
)

type CloudInitProvider struct {
	Dialer       unixDialer
	OpenFile     func(string) (io.ReadCloser, error)
	Stat         func(string) (os.FileInfo, error)
	PollInterval time.Duration
}

func (p CloudInitProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) domain.ProbeObservation {
	if machine.Runtime == nil || machine.Runtime.SerialPath == "" {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "cloud-init serial transport is not exposed"}
	}
	reader, follow, err := p.open(ctx, machine.Runtime.SerialPath)
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: connectionReason(ctx, err)}
	}
	defer func() { _ = reader.Close() }()
	if conn, ok := reader.(net.Conn); ok {
		if deadline, hasDeadline := ctx.Deadline(); hasDeadline {
			if err := conn.SetReadDeadline(deadline); err != nil {
				return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "cloud-init read deadline could not be configured"}
			}
		}
	}
	return p.read(ctx, reader, follow, spec)
}

func (p CloudInitProvider) open(ctx context.Context, path string) (io.ReadCloser, bool, error) {
	if p.OpenFile != nil {
		file, err := p.OpenFile(path)
		return file, true, err
	}
	if p.Dialer != nil {
		conn, err := p.Dialer.DialContext(ctx, "unix", path)
		return conn, false, err
	}
	stat := p.Stat
	if stat == nil {
		stat = os.Stat
	}
	info, err := stat(path)
	if err != nil {
		return nil, false, err
	}
	if info.Mode()&os.ModeSocket != 0 {
		conn, dialErr := (&net.Dialer{}).DialContext(ctx, "unix", path)
		return conn, false, dialErr
	}
	if !info.Mode().IsRegular() {
		return nil, false, errors.New("serial transport is not a regular file or socket")
	}
	file, err := os.Open(path)
	return file, true, err
}

func (p CloudInitProvider) read(ctx context.Context, reader io.Reader, follow bool, spec domain.ProbeSpec) domain.ProbeObservation {
	interval := p.PollInterval
	if interval <= 0 {
		interval = 20 * time.Millisecond
	}
	waitForData := func() bool {
		timer := time.NewTimer(interval)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		}
	}
	windowLimit := len(spec.SuccessMarker)
	if len(spec.FailureMarker) > windowLimit {
		windowLimit = len(spec.FailureMarker)
	}
	buffer := make([]byte, 1024)
	window := make([]byte, 0, windowLimit+1024)
	for {
		count, readErr := reader.Read(buffer)
		if count > 0 {
			window = append(window, buffer[:count]...)
			if spec.FailureMarker != "" && bytes.Contains(window, []byte(spec.FailureMarker)) {
				return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "cloud-init failure marker received"}
			}
			if spec.SuccessMarker != "" && bytes.Contains(window, []byte(spec.SuccessMarker)) {
				return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "cloud-init success marker received"}
			}
			if len(window) > windowLimit {
				window = append([]byte(nil), window[len(window)-windowLimit:]...)
			}
		}
		if errors.Is(readErr, io.EOF) && follow {
			if waitForData() {
				continue
			}
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: probeContextReason(ctx)}
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: probeContextReason(ctx)}
			}
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "serial connection closed before a readiness marker"}
		}
	}
}
