package reconcile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/state"
)

type RuntimeAlive func(domain.Machine) bool

type Reconciler struct {
	Store   *state.Store
	Network network.Manager
	Alive   RuntimeAlive
}

func New(store *state.Store, manager network.Manager) Reconciler {
	return Reconciler{Store: store, Network: manager, Alive: QEMUAlive}
}

func (r Reconciler) Reconcile(ctx context.Context) error {
	machines, err := r.Store.List()
	if err != nil {
		return err
	}
	alive := r.Alive
	if alive == nil {
		alive = QEMUAlive
	}
	stale := make(map[string]string)
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil || alive(machine) {
			continue
		}
		stale[machine.ID] = machine.Runtime.PIDFile
		if r.Network != nil {
			attachment := domain.NetworkAttachment{NamespacePID: machine.Runtime.NamespacePID}
			for _, nic := range machine.Runtime.NICs {
				attachment.NICs = append(attachment.NICs, domain.NICAttachment{NetworkID: nic.NetworkID, Tap: nic.Tap, NamespacePID: nic.NamespacePID})
			}
			if err := r.Network.Release(ctx, attachment); err != nil {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stale machine runtime could not be reconciled", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "stage", Value: "release machine networking"}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: "inspect the machine and its network interfaces before retrying", Cause: err}
			}
		}
	}
	if len(stale) == 0 {
		return nil
	}
	reconciled, err := r.Store.ReconcileRuntimes(stale)
	if err == nil {
		return nil
	}
	fields := []diagnostic.Field{{Label: "saved state", Value: "running"}, {Label: "observed runtime state", Value: "stopped"}}
	if len(reconciled) == 1 {
		fields = append([]diagnostic.Field{{Label: "machine", Value: reconciled[0].Name}}, fields...)
	}
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "stale machine runtime was cleaned but its saved state could not be updated", Fields: fields, Hint: "resolve the state database problem and retry machine inspection", Cause: err}
}

func QEMUAlive(machine domain.Machine) bool {
	if machine.Runtime == nil || machine.Runtime.PIDFile == "" {
		return false
	}
	data, err := os.ReadFile(machine.Runtime.PIDFile)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid < 1 {
		return false
	}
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
		if string(arguments[index]) == "-pidfile" && string(arguments[index+1]) == machine.Runtime.PIDFile {
			return true
		}
	}
	return false
}
