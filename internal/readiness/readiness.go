package readiness

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/domain"
)

type Dialer interface {
	DialContext(context.Context, uint32, uint32) (net.Conn, error)
}

type SSH struct {
	Dialer        Dialer
	RetryInterval time.Duration
}

func (s SSH) Wait(ctx context.Context, machine domain.Machine) error {
	interval := s.RetryInterval
	if interval == 0 {
		interval = time.Second
	}
	seenInstaller := false
	seenReboot := false
	for {
		conn, err := s.Dialer.DialContext(ctx, machine.VsockCID, 22)
		if err == nil {
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			banner := make([]byte, 4)
			_, readErr := io.ReadFull(conn, banner)
			conn.Close()
			if readErr == nil && strings.HasPrefix(string(banner), "SSH-") {
				if !machine.BootOnceNetwork || seenReboot {
					return nil
				}
				seenInstaller = true
			} else if seenInstaller {
				seenReboot = true
			}
		} else if seenInstaller {
			seenReboot = true
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("wait for machine %q readiness: %w", machine.Name, ctx.Err())
		case <-timer.C:
		}
	}
}
