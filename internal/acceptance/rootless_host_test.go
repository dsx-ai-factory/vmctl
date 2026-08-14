package acceptance

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	"github.com/awrenn/vm/internal/domain"
	vmnetwork "github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/state"
)

func TestRootlessQEMUsShareReconciledNamespace(t *testing.T) {
	if os.Getenv("VM_ROOTLESS_INTEGRATION") != "1" {
		t.Skip("set VM_ROOTLESS_INTEGRATION=1 under the installed vm AppArmor profile")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	store := state.New(t.TempDir())
	runtimeDir := t.TempDir()
	network := vmnetwork.NewLinuxManager(store, runtimeDir)
	backend := qemubackend.New(runtimeDir)

	start := func(id, name string) domain.Machine {
		machine := domain.Machine{
			ID: id, Name: name, Arch: "x86_64", CPUs: 1, MemoryMiB: 128,
			Network: "default", State: domain.MachineStopped, CreatedAt: time.Now(),
		}
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
		attachment, err := network.Prepare(ctx, machine)
		if err != nil {
			t.Fatal(err)
		}
		runtime, err := backend.Start(ctx, machine, attachment)
		if err != nil {
			_ = network.Release(ctx, attachment)
			t.Fatal(err)
		}
		machine.Runtime = runtime
		machine.State = domain.MachineRunning
		if _, err := store.Update(machine.ID, func(current *domain.Machine) error {
			*current = machine
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			pid, err := pidFromFile(runtime.PIDFile)
			if err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
			_ = network.Release(context.Background(), []domain.NetworkAttachment{{Tap: runtime.Tap}})
		})
		return machine
	}

	first := start("aaaaaaaa-0000-4000-8000-000000000000", "first")
	second := start("bbbbbbbb-0000-4000-8000-000000000000", "second")
	firstPID, err := pidFromFile(first.Runtime.PIDFile)
	if err != nil {
		t.Fatal(err)
	}
	secondPID, err := pidFromFile(second.Runtime.PIDFile)
	if err != nil {
		t.Fatal(err)
	}
	firstNamespace, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", firstPID))
	if err != nil {
		t.Fatal(err)
	}
	secondNamespace, err := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", secondPID))
	if err != nil {
		t.Fatal(err)
	}
	hostNamespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		t.Fatal(err)
	}
	if firstNamespace == hostNamespace || secondNamespace != firstNamespace {
		t.Fatalf("network namespaces: host=%q first=%q second=%q", hostNamespace, firstNamespace, secondNamespace)
	}
}

func pidFromFile(path string) (int, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid < 1 {
		return 0, fmt.Errorf("invalid PID file %q", path)
	}
	return pid, nil
}
