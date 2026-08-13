package probe

import (
	"bytes"
	"context"
	"fmt"
	"net"

	"github.com/awrenn/vm/internal/domain"
)

type CloudInitProvider struct{}

func (CloudInitProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) domain.ProbeObservation {
	if machine.Runtime == nil || machine.Runtime.SerialPath == "" {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "cloud-init serial transport is not exposed"}
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", machine.Runtime.SerialPath)
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: err.Error()}
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetReadDeadline(deadline)
	}
	windowLimit := len(spec.SuccessMarker)
	if len(spec.FailureMarker) > windowLimit {
		windowLimit = len(spec.FailureMarker)
	}
	buffer := make([]byte, 1024)
	window := make([]byte, 0, windowLimit+1024)
	for {
		count, readErr := conn.Read(buffer)
		if count > 0 {
			window = append(window, buffer[:count]...)
			if bytes.Contains(window, []byte(spec.FailureMarker)) {
				return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "cloud-init failure marker received"}
			}
			if bytes.Contains(window, []byte(spec.SuccessMarker)) {
				return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "cloud-init success marker received"}
			}
			if len(window) > windowLimit {
				window = append([]byte(nil), window[len(window)-windowLimit:]...)
			}
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: ctx.Err().Error()}
			}
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: fmt.Sprintf("read serial marker: %v", readErr)}
		}
	}
}
