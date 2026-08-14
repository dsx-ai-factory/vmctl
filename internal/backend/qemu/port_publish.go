package qemu

import (
	"context"
	"fmt"
	"strings"

	"github.com/awrenn/vm/internal/domain"
)

func (b *Backend) Publish(ctx context.Context, machine domain.Machine, publication domain.PortPublication) error {
	if machine.Runtime == nil || machine.Runtime.QMPPath == "" {
		return fmt.Errorf("machine %q has no QMP runtime", machine.Name)
	}
	command := fmt.Sprintf("hostfwd_add egress %s:%s:%d-:%d", publication.Protocol, publication.ListenAddress, publication.HostPort, publication.GuestPort)
	output, err := b.QMP.HumanMonitorCommand(ctx, machine.Runtime.QMPPath, command)
	if err != nil {
		return err
	}
	if strings.TrimSpace(output) != "" {
		return fmt.Errorf("publish port: %s", strings.TrimSpace(output))
	}
	return nil
}

func (b *Backend) Unpublish(ctx context.Context, machine domain.Machine, publication domain.PortPublication) error {
	if machine.Runtime == nil || machine.Runtime.QMPPath == "" {
		return fmt.Errorf("machine %q has no QMP runtime", machine.Name)
	}
	command := fmt.Sprintf("hostfwd_remove egress %s:%s:%d", publication.Protocol, publication.ListenAddress, publication.HostPort)
	output, err := b.QMP.HumanMonitorCommand(ctx, machine.Runtime.QMPPath, command)
	if err != nil {
		return err
	}
	if normalized := strings.ToLower(strings.TrimSpace(output)); normalized != "" && !strings.Contains(normalized, "removed") {
		return fmt.Errorf("unpublish port: %s", strings.TrimSpace(output))
	}
	return nil
}
