package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmstack "github.com/awrenn/vm/internal/stack"
	"github.com/awrenn/vm/internal/state"
)

type fakeExportManager struct {
	runtime    domain.ExportRuntimeState
	publishErr error
	hideErr    error
	publishes  int
	hides      int
}

func (*fakeExportManager) Prepare(context.Context, domain.Machine) (domain.NetworkAttachment, error) {
	return domain.NetworkAttachment{}, nil
}
func (*fakeExportManager) Release(context.Context, domain.NetworkAttachment) error { return nil }
func (*fakeExportManager) Destroy(context.Context, domain.Network) error           { return nil }
func (m *fakeExportManager) Publish(context.Context, domain.Network, domain.NetworkExport) error {
	m.publishes++
	if m.publishErr != nil {
		return m.publishErr
	}
	m.runtime = domain.ExportRuntimePresent
	return nil
}
func (m *fakeExportManager) Hide(context.Context, domain.Network, domain.NetworkExport) error {
	m.hides++
	if m.hideErr != nil {
		return m.hideErr
	}
	m.runtime = domain.ExportRuntimeAbsent
	return nil
}
func (m *fakeExportManager) Observe(context.Context, domain.Network, domain.NetworkExport) (domain.ExportRuntimeState, error) {
	return m.runtime, nil
}

func TestNetworkExportAndHidePersistStableIdentity(t *testing.T) {
	var stdout, stderr bytes.Buffer
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "default", Bridge: "vmbnetwork", MTU: 1500, CreatedAt: time.Now()}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	manager := &fakeExportManager{runtime: domain.ExportRuntimeAbsent}
	c := New(&stdout, &stderr)
	c.Store, c.Network, c.Reconciler = store, manager, nil
	if code := c.Run([]string{"network", "export", "default"}); code != 0 {
		t.Fatalf("export code = %d, stderr = %q", code, stderr.String())
	}
	first, err := store.NetworkExport(network.ID)
	if err != nil {
		t.Fatal(err)
	}
	if first.DesiredState != domain.ExportVisible || first.OperationState != domain.ExportReady {
		t.Fatalf("export state = %#v", first)
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"network", "hide", "default"}); code != 0 {
		t.Fatalf("hide code = %d, stderr = %q", code, stderr.String())
	}
	hidden, err := store.NetworkExport(network.ID)
	if err != nil {
		t.Fatal(err)
	}
	if hidden.ID != first.ID || hidden.HostInterface != first.HostInterface || hidden.HostMAC != first.HostMAC || hidden.DesiredState != domain.ExportHidden {
		t.Fatalf("hidden export identity changed: before %#v after %#v", first, hidden)
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"network", "export", "default"}); code != 0 {
		t.Fatalf("repair code = %d, stderr = %q", code, stderr.String())
	}
	repaired, err := store.NetworkExport(network.ID)
	if err != nil {
		t.Fatal(err)
	}
	if repaired.ID != first.ID || repaired.HostInterface != first.HostInterface || repaired.HostMAC != first.HostMAC {
		t.Fatalf("repaired export identity changed: before %#v after %#v", first, repaired)
	}
}

func TestNetworkExportPermissionFailureRollsBackInitialIntent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	manager := &fakeExportManager{runtime: domain.ExportRuntimeAbsent, publishErr: &vmnetwork.HostPrivilegeError{
		Network: network.Name, Operation: "publish host veth", Err: errors.New("operation not permitted"),
	}}
	c := New(&stdout, &stderr)
	c.Store, c.Network, c.Reconciler = store, manager, nil
	if code := c.Run([]string{"network", "export", network.Name}); code != 1 {
		t.Fatalf("export code = %d, want 1", code)
	}
	wantPrefix := "vm: host privileges are required to export the network\n" +
		"  network: provisioning\n" +
		"  required capability: CAP_NET_ADMIN\n"
	if !strings.HasPrefix(stderr.String(), wantPrefix) || !strings.Contains(stderr.String(), "--state-dir "+store.Dir()+" network export provisioning") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if exports, err := store.ListNetworkExports(); err != nil || len(exports) != 0 {
		t.Fatalf("exports after failed initial publish = %#v, %v", exports, err)
	}
}

func TestNetworkHidePermissionFailureKeepsVisibleIntent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	export := vmnetwork.NewExport(network, "export-id", time.Now())
	export.DesiredState = domain.ExportVisible
	export.OperationState = domain.ExportReady
	if err := store.AddNetworkExport(export); err != nil {
		t.Fatal(err)
	}
	manager := &fakeExportManager{runtime: domain.ExportRuntimePresent, hideErr: &vmnetwork.HostPrivilegeError{
		Network: network.Name, Operation: "withdraw host veth", Err: errors.New("operation not permitted"),
	}}
	c := New(&stdout, &stderr)
	c.Store, c.Network, c.Reconciler = store, manager, nil
	if code := c.Run([]string{"network", "unexport", network.Name}); code != 1 {
		t.Fatalf("unexport code = %d, want 1", code)
	}
	wantPrefix := "vm: host privileges are required to unexport the network\n" +
		"  network: provisioning\n" +
		"  required capability: CAP_NET_ADMIN\n"
	if !strings.HasPrefix(stderr.String(), wantPrefix) || !strings.Contains(stderr.String(), "--state-dir "+store.Dir()+" network unexport provisioning") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	got, err := store.NetworkExport(network.ID)
	if err != nil || got.DesiredState != domain.ExportVisible || got.OperationState != domain.ExportReady {
		t.Fatalf("export after failed hide = %#v, %v", got, err)
	}
}

func TestStackWarnsOnceWhenVisibleExportIsAbsent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500, Stack: "lab"}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	export := vmnetwork.NewExport(network, "export-id", time.Now())
	export.DesiredState = domain.ExportVisible
	export.OperationState = domain.ExportReady
	if err := store.AddNetworkExport(export); err != nil {
		t.Fatal(err)
	}
	c := New(&stdout, &stderr)
	c.Store = store
	c.Network = &fakeExportManager{runtime: domain.ExportRuntimeAbsent}
	if err := c.warnStackExportDrift(vmstack.Config{Name: "lab"}); err != nil {
		t.Fatal(err)
	}
	want := "warning: network \"provisioning\" was exported but its host veth is absent; run `vm network export provisioning` to repair it\n"
	if stderr.String() != want {
		t.Fatalf("warning = %q, want %q", stderr.String(), want)
	}
	if strings.Count(stderr.String(), "warning:") != 1 {
		t.Fatalf("warning count = %d", strings.Count(stderr.String(), "warning:"))
	}
}
