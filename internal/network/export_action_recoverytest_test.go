//go:build recoverytest

package network

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/action"
	toolip "github.com/awrenn/vm/internal/clients/ip"
	ipdry "github.com/awrenn/vm/internal/clients/ip/dryrun"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/recoverymatrix"
	"github.com/awrenn/vm/internal/state"
)

type exportRecoveryFixture struct {
	store   *state.Store
	client  *ipdry.Client
	service ExportService
	network domain.Network
}

func newExportRecoveryFixture(t *testing.T) exportRecoveryFixture {
	t.Helper()
	store := state.MustNew(t.TempDir())
	const namespacePID = 4242
	network := domain.Network{
		ID: "network-id", Name: "provisioning", Bridge: "vmb-provisioning",
		MTU: 1500, NamespacePID: namespacePID,
	}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	client := ipdry.New()
	client.AddNamespace(namespacePID, network.ID)
	if err := client.EnsureBridge(t.Context(), namespacePID, toolip.Bridge{Name: network.Bridge, MTU: network.MTU}); err != nil {
		t.Fatal(err)
	}
	runtime := NewRuntimeServicesWithClients(store, client, nil).Exports
	service := NewExportService(store, runtime)
	service.NewID = func() (string, error) { return "export-id", nil }
	service.Now = func() time.Time { return time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC) }
	return exportRecoveryFixture{store: store, client: client, service: service, network: network}
}

func (f exportRecoveryFixture) assertConverged(t *testing.T, result ExportResult) {
	t.Helper()
	if result.Export.ID != "export-id" || result.Export.DesiredState != domain.ExportVisible || result.Export.OperationState != domain.ExportReady {
		t.Fatalf("export result = %#v", result.Export)
	}
	saved, err := f.store.NetworkExport(t.Context(), f.network.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved != result.Export {
		t.Fatalf("saved export = %#v, want %#v", saved, result.Export)
	}
	observed, err := f.client.ObserveExport(t.Context(), f.network.NamespacePID, ipExport(f.network, saved))
	if err != nil || observed.State != toolip.ExportPresent {
		t.Fatalf("runtime export = %#v, %v", observed, err)
	}
}

func TestExportServiceRecoversAfterEveryDiscoveredAction(t *testing.T) {
	baseline := newExportRecoveryFixture(t)
	discovery := recoverymatrix.NewRecorder()
	result, err := baseline.service.Export(action.WithController(t.Context(), discovery), baseline.network)
	if err != nil {
		t.Fatal(err)
	}
	baseline.assertConverged(t, result)

	wantPlan := []string{
		"add network export state",
		toolip.DescribeExportCreateVeth,
		toolip.DescribeExportEnterNamespace,
		toolip.DescribeExportIdentifyHost,
		toolip.DescribeExportMovePeer,
		toolip.DescribeExportIdentifyPeer,
		toolip.DescribeExportAttachPeer,
		toolip.DescribeExportEnableHost,
		toolip.DescribeExportLeaveNamespace,
		"update network export state",
	}
	gotPlan := discovery.Plan()
	if !reflect.DeepEqual(gotPlan, wantPlan) {
		t.Fatalf("discovered plan = %#v, want %#v", gotPlan, wantPlan)
	}

	for index, description := range discovery.Plan() {
		for _, phase := range []recoverymatrix.Phase{recoverymatrix.Before, recoverymatrix.After} {
			name := fmt.Sprintf("%02d-%s-%s", index+1, description, phase)
			t.Run(name, func(t *testing.T) {
				fixture := newExportRecoveryFixture(t)
				injected := errors.New("injected action failure")
				controller := recoverymatrix.NewInjector(recoverymatrix.Injection{
					Occurrence: index + 1, Phase: phase, Err: injected,
				})
				_, firstErr := fixture.service.Export(action.WithController(t.Context(), controller), fixture.network)
				if !errors.Is(firstErr, injected) {
					t.Fatalf("first Export() error = %v, want injected failure", firstErr)
				}

				retryController := recoverymatrix.NewRecorder()
				retried, retryErr := fixture.service.Export(action.WithController(t.Context(), retryController), fixture.network)
				if retryErr != nil {
					t.Fatalf("retry Export() error = %v; first trace = %#v; retry trace = %#v", retryErr, controller.Events(), retryController.Events())
				}
				fixture.assertConverged(t, retried)
			})
		}
	}
}
