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
			attachments := make([]domain.NetworkAttachment, 0, len(machine.Runtime.NICs))
			for _, nic := range machine.Runtime.NICs {
				attachments = append(attachments, domain.NetworkAttachment{
					NetworkID: nic.NetworkID, Tap: nic.Tap, NamespacePID: machine.Runtime.NamespacePID,
				})
			}
			if err := r.Network.Release(ctx, attachments); err != nil {
				return fmt.Errorf("clean stale runtime for %q: %w", machine.Name, err)
			}
		}
	}
	if len(stale) == 0 {
		return nil
	}
	_, err = r.Store.ReconcileRuntimes(stale)
	return err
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
