package qemu

import (
	"context"
	"fmt"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
)

func (b *Backend) Publish(ctx context.Context, machine domain.Machine, publication domain.PortPublication) error {
	if machine.Runtime == nil || machine.Runtime.QMPPath == "" {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine runtime information is incomplete", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "missing field", Value: "QMP endpoint"}}, Hint: "inspect the machine and recreate it if its runtime state is corrupt"}
	}
	command := fmt.Sprintf("hostfwd_add egress %s:%s:%d-:%d", publication.Protocol, publication.ListenAddress, publication.HostPort, publication.GuestPort)
	output, err := b.QMP.HumanMonitorCommand(ctx, machine.Runtime.QMPPath, command)
	if err != nil {
		return qmpControlError(machine, "publish port", err)
	}
	if strings.TrimSpace(output) != "" {
		return publicationError("port publication failed", machine, publication, fmt.Errorf("QEMU rejected publication: %s", strings.TrimSpace(output)))
	}
	return nil
}

func (b *Backend) Unpublish(ctx context.Context, machine domain.Machine, publication domain.PortPublication) error {
	if machine.Runtime == nil || machine.Runtime.QMPPath == "" {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine runtime information is incomplete", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "missing field", Value: "QMP endpoint"}}, Hint: "inspect the machine and recreate it if its runtime state is corrupt"}
	}
	command := fmt.Sprintf("hostfwd_remove egress %s:%s:%d", publication.Protocol, publication.ListenAddress, publication.HostPort)
	output, err := b.QMP.HumanMonitorCommand(ctx, machine.Runtime.QMPPath, command)
	if err != nil {
		return qmpControlError(machine, "remove port publication", err)
	}
	if normalized := strings.ToLower(strings.TrimSpace(output)); normalized != "" && !strings.Contains(normalized, "removed") {
		return publicationError("port publication could not be removed", machine, publication, fmt.Errorf("QEMU rejected removal: %s", strings.TrimSpace(output)))
	}
	return nil
}

func publicationError(summary string, machine domain.Machine, publication domain.PortPublication, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{
		{Label: "machine", Value: machine.Name},
		{Label: "host endpoint", Value: fmt.Sprintf("%s:%d", publication.ListenAddress, publication.HostPort)},
		{Label: "guest endpoint", Value: fmt.Sprintf("%d/%s", publication.GuestPort, publication.Protocol)},
	}, Cause: cause}
}
