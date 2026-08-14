package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	vmnetwork "github.com/awrenn/vm/internal/network"
)

type networkExportView struct {
	domain.NetworkExport
	Network string                    `json:"network"`
	Runtime domain.ExportRuntimeState `json:"runtime"`
}

func (c *CLI) networkExport(args []string) int {
	flags := flag.NewFlagSet("network export", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	format := flags.String("format", "text", "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 || (*format != "text" && *format != "json") {
		fmt.Fprintln(c.Stderr, "usage: vm network export [--format text|json] <network>")
		return 2
	}
	network, err := c.resolveNetwork(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	manager, ok := c.Network.(vmnetwork.ExportManager)
	if !ok {
		return c.fail(errors.New("network backend does not support host exports"))
	}
	export, err := c.Store.NetworkExport(network.ID)
	created := false
	if errors.Is(err, identifier.ErrNotFound) {
		id, idErr := identifier.New()
		if idErr != nil {
			return c.fail(idErr)
		}
		export = vmnetwork.NewExport(network, id, time.Now().UTC())
		if err := c.Store.AddNetworkExport(export); err != nil {
			return c.fail(err)
		}
		created = true
	} else if err != nil {
		return c.fail(err)
	}
	previous := export
	export.OperationState = domain.ExportApplying
	export.UpdatedAt = time.Now().UTC()
	if !created {
		if err := c.Store.UpdateNetworkExport(export); err != nil {
			return c.fail(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := manager.Publish(ctx, network, export); err != nil {
		if created {
			_ = c.Store.RemoveNetworkExport(export.ID)
		} else {
			previous.OperationState = domain.ExportReady
			previous.UpdatedAt = time.Now().UTC()
			_ = c.Store.UpdateNetworkExport(previous)
		}
		return c.exportFailure(err, network.Name, "export")
	}
	export.DesiredState = domain.ExportVisible
	export.OperationState = domain.ExportReady
	export.UpdatedAt = time.Now().UTC()
	if err := c.Store.UpdateNetworkExport(export); err != nil {
		return c.fail(fmt.Errorf("record published network export: %w", err))
	}
	observed, err := manager.Observe(ctx, network, export)
	if err != nil {
		return c.fail(err)
	}
	return c.printNetworkExport(network, export, observed, *format)
}

func (c *CLI) networkHide(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(c.Stderr, "usage: vm network hide <network>")
		return 2
	}
	network, err := c.resolveNetwork(args[0])
	if err != nil {
		return c.fail(err)
	}
	export, err := c.Store.NetworkExport(network.ID)
	if errors.Is(err, identifier.ErrNotFound) {
		return c.fail(fmt.Errorf("network %q has never been exported", network.Name))
	}
	if err != nil {
		return c.fail(err)
	}
	manager, ok := c.Network.(vmnetwork.ExportManager)
	if !ok {
		return c.fail(errors.New("network backend does not support host exports"))
	}
	previous := export
	export.OperationState = domain.ExportApplying
	export.UpdatedAt = time.Now().UTC()
	if err := c.Store.UpdateNetworkExport(export); err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := manager.Hide(ctx, network, export); err != nil {
		previous.OperationState = domain.ExportReady
		previous.UpdatedAt = time.Now().UTC()
		_ = c.Store.UpdateNetworkExport(previous)
		return c.exportFailure(err, network.Name, "hide")
	}
	export.DesiredState = domain.ExportHidden
	export.OperationState = domain.ExportReady
	export.UpdatedAt = time.Now().UTC()
	if err := c.Store.UpdateNetworkExport(export); err != nil {
		return c.fail(fmt.Errorf("record hidden network export: %w", err))
	}
	fmt.Fprintln(c.Stdout, network.Name)
	return 0
}

func (c *CLI) networkInspect(args []string) int {
	flags := flag.NewFlagSet("network inspect", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	format := flags.String("format", "text", "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 || (*format != "text" && *format != "json") {
		fmt.Fprintln(c.Stderr, "usage: vm network inspect [--format text|json] <network>")
		return 2
	}
	network, err := c.resolveNetwork(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	export, err := c.Store.NetworkExport(network.ID)
	if errors.Is(err, identifier.ErrNotFound) {
		if *format == "json" {
			return c.writeJSON(struct {
				Network domain.Network `json:"network"`
			}{Network: network})
		}
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintf(w, "ID\t%s\nNAME\t%s\nBRIDGE\t%s\nMTU\t%d\nEXPORT\tnone\n", network.ID, network.Name, network.Bridge, network.MTU)
		if err := w.Flush(); err != nil {
			return c.fail(err)
		}
		return 0
	}
	if err != nil {
		return c.fail(err)
	}
	observed, err := c.observeExport(network, export)
	if err != nil {
		return c.fail(err)
	}
	return c.printNetworkExport(network, export, observed, *format)
}

func (c *CLI) networkReconcile(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(c.Stderr, "usage: vm network reconcile")
		return 2
	}
	networks, err := c.Store.ListNetworks()
	if err != nil {
		return c.fail(err)
	}
	exports, err := c.Store.ListNetworkExports()
	if err != nil {
		return c.fail(err)
	}
	byID := make(map[string]domain.Network, len(networks))
	for _, network := range networks {
		byID[network.ID] = network
	}
	for _, export := range exports {
		network, ok := byID[export.NetworkID]
		if !ok {
			continue
		}
		observed, observeErr := c.observeExport(network, export)
		if observeErr != nil {
			return c.fail(observeErr)
		}
		fmt.Fprintf(c.Stdout, "%s\t%s\t%s\n", network.Name, export.DesiredState, observed)
	}
	return 0
}

func (c *CLI) observeExport(network domain.Network, export domain.NetworkExport) (domain.ExportRuntimeState, error) {
	manager, ok := c.Network.(vmnetwork.ExportManager)
	if !ok {
		return domain.ExportRuntimeAbsent, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return manager.Observe(ctx, network, export)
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
	var privilege *vmnetwork.HostPrivilegeError
	if errors.As(err, &privilege) {
		if command == "hide" {
			fmt.Fprintf(c.Stderr, "hide network %q failed to %s: %v\n", network, privilege.Operation, privilege.Err)
		} else {
			fmt.Fprintln(c.Stderr, privilege.Error())
		}
		fmt.Fprintf(c.Stderr, "this action requires %s in the host network namespace\n", privilege.RequiredCapability())
		fmt.Fprintf(c.Stderr, "retry with: sudo vm network %s %s\n", command, network)
		return 1
	}
	return c.fail(err)
}

func (c *CLI) resolveNetwork(target string) (domain.Network, error) {
	if target == "default" {
		return c.ensureDefaultNetwork()
	}
	return c.Store.ResolveNetwork(target)
}
