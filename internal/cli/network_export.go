package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	vmnetwork "github.com/awrenn/vm/internal/network"
)

type networkExportView struct {
	domain.NetworkExport
	Network string                    `json:"network"`
	Runtime domain.ExportRuntimeState `json:"runtime"`
}

func (c *CLI) networkExport(ctx context.Context, args []string, format string) int {
	if len(args) != 1 || (format != "text" && format != "json") {
		return c.usageFail(requiredInput("network", "vm network export", "vm network export [--format text|json] <network>"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	network, err := c.resolveNetwork(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	manager := c.networkExportManager()
	service := vmnetwork.NewExportService(c.Store, manager)
	plan, err := service.PlanExport(ctx, network)
	if err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := service.Apply(ctx, plan)
	if err != nil {
		return c.exportFailure(err, network.Name, "export")
	}
	return c.printNetworkExport(result.Network, result.Export, result.Observed, format)
}

func (c *CLI) networkHide(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network", "vm network unexport", "vm network unexport <network>"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	network, err := c.resolveNetwork(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	manager := c.networkExportManager()
	service := vmnetwork.NewExportService(c.Store, manager)
	plan, err := service.PlanUnexport(ctx, network)
	if err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := service.Apply(ctx, plan); err != nil {
		return c.exportFailure(err, network.Name, "unexport")
	}
	fmt.Fprintln(c.Stdout, network.Name)
	return 0
}

func (c *CLI) networkInspect(ctx context.Context, args []string, format string) int {
	if len(args) != 1 || (format != "text" && format != "json") {
		return c.usageFail(requiredInput("network", "vm network inspect", "vm network inspect [--format text|json] <network>"))
	}
	observation, err := c.networkObservationService().Inspect(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	if observation.Export == nil {
		if format == "json" {
			return c.writeJSON(struct {
				Network domain.Network `json:"network"`
			}{Network: observation.Network})
		}
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		network := observation.Network
		fmt.Fprintf(w, "ID\t%s\nNAME\t%s\nBRIDGE\t%s\nMTU\t%d\nEXPORT\tnone\n", network.ID, network.Name, network.Bridge, network.MTU)
		if err := w.Flush(); err != nil {
			return c.fail(err)
		}
		return 0
	}
	return c.printNetworkExport(observation.Network, *observation.Export, observation.Runtime, format)
}

func (c *CLI) networkReconcile(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm network reconcile", args, "vm network reconcile"))
	}
	observations, err := c.networkObservationService().Reconcile(ctx)
	if err != nil {
		return c.fail(err)
	}
	for _, observation := range observations {
		if observation.Export == nil {
			continue
		}
		fmt.Fprintf(c.Stdout, "%s\t%s\t%s\n", observation.Network.Name, observation.Export.DesiredState, observation.Runtime)
	}
	return 0
}

func (c *CLI) networkObservationService() vmnetwork.ObservationService {
	manager := c.networkExportManager()
	return vmnetwork.NewObservationService(c.Store, manager, c.Reconciler)
}

func (c *CLI) networkExportManager() vmnetwork.ExportManager {
	if manager, ok := c.Network.(vmnetwork.ExportManager); ok {
		return manager
	}
	return c.NetworkExports
}

func (c *CLI) printNetworkExport(network domain.Network, export domain.NetworkExport, observed domain.ExportRuntimeState, format string) int {
	if format == "json" {
		return c.writeJSON(networkExportView{NetworkExport: export, Network: network.Name, Runtime: observed})
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(w, "NETWORK\t%s\nID\t%s\nSTATE\t%s\nRUNTIME\t%s\nHOST INTERFACE\t%s\nVM INTERFACE\t%s\nMAC\t%s\nMTU\t%d\n",
		network.Name, export.ID, export.DesiredState, observed, export.HostInterface,
		export.NetworkInterface, export.HostMAC, export.MTU)
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) writeJSON(value any) int {
	encoder := json.NewEncoder(c.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) exportFailure(err error, network, command string) int {
	var structured *diagnostic.Error
	if errors.As(err, &structured) && len(structured.Related) != 0 {
		return c.fail(err)
	}
	var privilege *vmnetwork.HostPrivilegeError
	if errors.As(err, &privilege) {
		executable, executableErr := os.Executable()
		if executableErr != nil {
			executable = "vm"
		}
		retry := fmt.Sprintf("sudo %s --state-dir %s network %s %s", shellArgument(executable), shellArgument(c.Store.Dir()), command, shellArgument(network))
		return c.fail(&diagnostic.Error{Code: diagnostic.CodePermission, Summary: "host privileges are required to " + map[string]string{"export": "export the network", "unexport": "unexport the network"}[command], Fields: []diagnostic.Field{{Label: "network", Value: network}, {Label: "required capability", Value: privilege.RequiredCapability()}}, Hint: "retry with '" + retry + "'", Cause: err, Related: []error{executableErr}})
	}
	return c.fail(err)
}

func shellArgument(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\n'\"") {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func (c *CLI) resolveNetwork(ctx context.Context, target string) (domain.Network, error) {
	if target == "default" {
		return c.ensureDefaultNetwork(ctx)
	}
	return c.Store.ResolveNetwork(ctx, target)
}
