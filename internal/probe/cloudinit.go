package probe

import (
	"bytes"
	"context"
	"net"

	"github.com/awrenn/vm/internal/domain"
)

type CloudInitProvider struct{ Dialer unixDialer }

func (p CloudInitProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) domain.ProbeObservation {
	if machine.Runtime == nil || machine.Runtime.SerialPath == "" {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "cloud-init serial transport is not exposed"}
	}
	dialer := p.Dialer
	if dialer == nil {
		dialer = &net.Dialer{}
	}
	conn, err := dialer.DialContext(ctx, "unix", machine.Runtime.SerialPath)
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: connectionReason(ctx, err)}
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetReadDeadline(deadline); err != nil {
			return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "cloud-init read deadline could not be configured"}
		}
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
				return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: probeContextReason(ctx)}
			}
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "serial connection closed before a readiness marker"}
		}
	}
}
