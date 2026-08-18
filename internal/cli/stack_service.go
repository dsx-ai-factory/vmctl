package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	vmbackend "github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/lifecycle"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmstack "github.com/awrenn/vm/internal/stack"
)

type stackRuntime struct {
	cli           *CLI
	pendingStarts map[string]context.CancelFunc
}

func (c *CLI) stackService() vmstack.StackService {
	return vmstack.NewStackService(c.Store, &stackRuntime{cli: c, pendingStarts: make(map[string]context.CancelFunc)})
}

func (r *stackRuntime) CreateNetwork(_ context.Context, network domain.Network) error {
	return r.cli.Store.AddNetwork(network)
}

func (r *stackRuntime) CreateMachine(ctx context.Context, resolved vmstack.ResolvedMachine) (domain.Machine, error) {
	machine := machineFromResolvedSpec(resolved.Spec, time.Now().UTC())
	image := resolved.Image
	request := lifecycle.CreationRequest{
		Machine: machine, Image: &image, Start: true,
		StartOptions: vmbackend.StartOptions{WaitForCloudInit: resolved.WaitReady},
	}
	service := r.cli.machineService()
	plan, err := service.PlanCreation(request)
	if err != nil {
		return domain.Machine{}, err
	}
	opCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(2*time.Minute, cancel)
	running, err := service.ApplyCreation(opCtx, plan, request)
	timer.Stop()
	if err != nil {
		cancel()
		return domain.Machine{}, err
	}
	r.retainStartContext(running.ID, resolved.WaitReady, cancel)
	return running, nil
}

func (r *stackRuntime) StartMachine(ctx context.Context, target string, waitForCloudInit bool) (domain.Machine, error) {
	opCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(15*time.Second, cancel)
	running, err := r.cli.machineService().Start(opCtx, target, vmbackend.StartOptions{WaitForCloudInit: waitForCloudInit})
	timer.Stop()
	if err != nil {
		cancel()
		return domain.Machine{}, err
	}
	r.retainStartContext(running.ID, waitForCloudInit, cancel)
	return running, nil
}

func (r *stackRuntime) retainStartContext(target string, waitReady bool, cancel context.CancelFunc) {
	if !waitReady {
		cancel()
		return
	}
	if previous := r.pendingStarts[target]; previous != nil {
		previous()
	}
	r.pendingStarts[target] = cancel
}

func (r *stackRuntime) releaseStartContext(target string) {
	if cancel := r.pendingStarts[target]; cancel != nil {
		delete(r.pendingStarts, target)
		cancel()
	}
}

func (r *stackRuntime) WaitMachineReady(ctx context.Context, target, timeout string) error {
	defer r.releaseStartContext(target)
	return r.cli.waitStackReady(ctx, target, timeout)
}

func (r *stackRuntime) StopMachine(ctx context.Context, target string) (domain.Machine, error) {
	opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return r.cli.machineService().Stop(opCtx, target)
}

func (r *stackRuntime) KillMachine(ctx context.Context, target string) (domain.Machine, error) {
	opCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return r.cli.machineService().Kill(opCtx, target)
}

func (r *stackRuntime) DestroyMachine(_ context.Context, target string) (domain.Machine, error) {
	machine, err := r.cli.Store.Resolve(target)
	if err != nil {
		return domain.Machine{}, err
	}
	if err := r.cli.clearPublications(machine); err != nil {
		return domain.Machine{}, err
	}
	removed, err := r.cli.Store.Remove(machine.ID)
	if err != nil {
		return domain.Machine{}, err
	}
	machineDir := filepath.Join(r.cli.Store.Dir(), "machines", removed.ID)
	if err := os.RemoveAll(machineDir); err != nil {
		return domain.Machine{}, deletedMachineStorageError(removed, machineDir, err)
	}
	return removed, nil
}

func (r *stackRuntime) DestroyNetwork(ctx context.Context, network domain.Network, options vmstack.DownOptions) error {
	removed, err := r.cli.Store.RemoveNetwork(network.ID)
	if err != nil {
		return err
	}
	if r.cli.Network == nil {
		return nil
	}
	opCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err = r.cli.Network.Destroy(opCtx, removed)
	cancel()
	if err == nil {
		return nil
	}
	if rollbackErr := r.cli.Store.AddNetwork(removed); rollbackErr != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "network runtime and saved state may disagree", Fields: []diagnostic.Field{{Label: "network", Value: removed.Name}, {Label: "operation", Value: "delete"}, {Label: "saved state", Value: "network may be absent"}, {Label: "possible runtime state", Value: "network may still exist"}}, Hint: "inspect the network runtime and state database before retrying", Cause: err, Related: []error{rollbackErr}}
	}
	var privilege *vmnetwork.HostPrivilegeError
	if errors.As(err, &privilege) {
		arguments := []string{"stack", "down"}
		if options.Force {
			arguments = append(arguments, "--force")
		}
		arguments = append(arguments, "-f", options.Source)
		retry, executableErr := r.cli.privilegedVMCommand(arguments...)
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "host privileges are required to delete the stack network", Fields: []diagnostic.Field{{Label: "network", Value: removed.Name}, {Label: "required capability", Value: privilege.RequiredCapability()}, {Label: "recovery", Value: "the network record was restored"}}, Hint: fmt.Sprintf("retry stack destruction with '%s'", retry), Cause: err, Related: []error{executableErr}}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network could not be deleted", Fields: []diagnostic.Field{{Label: "network", Value: removed.Name}, {Label: "stage", Value: "remove network runtime"}, {Label: "recovery", Value: "the network record was restored"}}, Hint: "inspect the network runtime before retrying", Cause: err}
}

func (r *stackRuntime) InspectNetworkExports(_ context.Context, config vmstack.Config) error {
	return r.cli.warnStackExportDrift(config)
}
