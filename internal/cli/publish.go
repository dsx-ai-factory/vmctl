package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
)

func (c *CLI) publish(args []string) int {
	if len(args) > 0 && (args[0] == "list" || args[0] == "ls") {
		return c.publishList(args[1:])
	}
	if len(args) != 1 {
		fmt.Fprintln(c.Stderr, "usage: vm publish <host-port>:<machine>:<guest-port>")
		return 2
	}
	publication, target, err := parsePublication(args[0])
	if err != nil {
		return c.fail(err)
	}
	machine, err := c.Store.Resolve(target)
	if err != nil {
		return c.fail(err)
	}
	if machine.State != domain.MachineRunning {
		return c.fail(fmt.Errorf("machine %q is %s, want running", machine.Name, machine.State))
	}
	if !machine.AllowEgress {
		return c.fail(fmt.Errorf("machine %q has no egress NIC; publishing requires --allow-egress", machine.Name))
	}
	for _, existing := range machine.Publications {
		if existing.Protocol == publication.Protocol && existing.HostPort == publication.HostPort {
			return c.fail(fmt.Errorf("host port %s:%d/%s is already published", existing.ListenAddress, existing.HostPort, existing.Protocol))
		}
	}
	manager, ok := c.Backend.(backend.PortPublisher)
	if !ok {
		return c.fail(fmt.Errorf("VM backend does not support port publishing"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := manager.Publish(ctx, machine, publication); err != nil {
		return c.fail(err)
	}
	if _, err := c.Store.Update(machine.ID, func(current *domain.Machine) error {
		current.Publications = append(current.Publications, publication)
		return nil
	}); err != nil {
		_ = manager.Unpublish(ctx, machine, publication)
		return c.fail(err)
	}
	fmt.Fprintf(c.Stdout, "%s:%d -> %s:%d/%s\n", publication.ListenAddress, publication.HostPort, machine.Name, publication.GuestPort, publication.Protocol)
	return 0
}

func (c *CLI) unpublish(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(c.Stderr, "usage: vm unpublish <host-port>[/tcp]")
		return 2
	}
	hostPort, err := parseHostPort(args[0])
	if err != nil {
		return c.fail(err)
	}
	machines, err := c.Store.List()
	if err != nil {
		return c.fail(err)
	}
	for _, machine := range machines {
		for _, publication := range machine.Publications {
			if publication.Protocol != "tcp" || publication.HostPort != hostPort {
				continue
			}
			if err := c.removePublication(machine, publication); err != nil {
				return c.fail(err)
			}
			fmt.Fprintf(c.Stdout, "%s:%d/%s\n", publication.ListenAddress, publication.HostPort, publication.Protocol)
			return 0
		}
	}
	return c.fail(fmt.Errorf("host port 127.0.0.1:%d/tcp is not published", hostPort))
}

func (c *CLI) publishList(args []string) int {
	if len(args) > 1 {
		fmt.Fprintln(c.Stderr, "usage: vm publish list [machine]")
		return 2
	}
	machines, err := c.Store.List()
	if err != nil {
		return c.fail(err)
	}
	if len(args) == 1 {
		machine, resolveErr := c.Store.Resolve(args[0])
		if resolveErr != nil {
			return c.fail(resolveErr)
		}
		machines = []domain.Machine{machine}
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "HOST\tMACHINE\tGUEST\tPROTOCOL")
	for _, machine := range machines {
		for _, publication := range machine.Publications {
			fmt.Fprintf(w, "%s:%d\t%s\t%d\t%s\n", publication.ListenAddress, publication.HostPort, machine.Name, publication.GuestPort, publication.Protocol)
		}
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) removePublication(machine domain.Machine, publication domain.PortPublication) error {
	if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
		manager, ok := c.Backend.(backend.PortPublisher)
		if !ok {
			return fmt.Errorf("VM backend does not support port publishing")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := manager.Unpublish(ctx, machine, publication); err != nil {
			return err
		}
	}
	_, err := c.Store.Update(machine.ID, func(current *domain.Machine) error {
		kept := current.Publications[:0]
		for _, candidate := range current.Publications {
			if candidate.Protocol != publication.Protocol || candidate.HostPort != publication.HostPort {
				kept = append(kept, candidate)
			}
		}
		current.Publications = kept
		return nil
	})
	return err
}

func (c *CLI) clearPublications(machine domain.Machine) error {
	for _, publication := range append([]domain.PortPublication(nil), machine.Publications...) {
		if err := c.removePublication(machine, publication); err != nil {
			return err
		}
		for index := range machine.Publications {
			if machine.Publications[index] == publication {
				machine.Publications = append(machine.Publications[:index], machine.Publications[index+1:]...)
				break
			}
		}
	}
	return nil
}

func parsePublication(raw string) (domain.PortPublication, string, error) {
	parts := strings.Split(raw, ":")
	if len(parts) != 3 || parts[1] == "" {
		return domain.PortPublication{}, "", fmt.Errorf("invalid publication %q; want HOST_PORT:MACHINE:GUEST_PORT", raw)
	}
	guestText := strings.TrimSuffix(parts[2], "/tcp")
	if strings.Contains(guestText, "/") || (guestText == parts[2] && strings.Contains(parts[2], "/")) {
		return domain.PortPublication{}, "", fmt.Errorf("invalid publication %q; only tcp is supported", raw)
	}
	host, err := portNumber(parts[0])
	if err != nil {
		return domain.PortPublication{}, "", err
	}
	guest, err := portNumber(guestText)
	if err != nil {
		return domain.PortPublication{}, "", err
	}
	return domain.PortPublication{ListenAddress: "127.0.0.1", HostPort: host, GuestPort: guest, Protocol: "tcp"}, parts[1], nil
}

func parseRunPublications(values []string) ([]domain.PortPublication, error) {
	result := make([]domain.PortPublication, 0, len(values))
	for _, raw := range values {
		parts := strings.Split(raw, ":")
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid --publish %q; want HOST_PORT:GUEST_PORT", raw)
		}
		host, err := portNumber(parts[0])
		if err != nil {
			return nil, err
		}
		guest, err := portNumber(parts[1])
		if err != nil {
			return nil, err
		}
		result = append(result, domain.PortPublication{ListenAddress: "127.0.0.1", HostPort: host, GuestPort: guest, Protocol: "tcp"})
	}
	return result, nil
}

func parseHostPort(raw string) (int, error) {
	parts := strings.Split(raw, "/")
	if len(parts) > 2 || (len(parts) == 2 && parts[1] != "tcp") {
		return 0, fmt.Errorf("invalid host port %q; only tcp is supported", raw)
	}
	return portNumber(parts[0])
}

func portNumber(raw string) (int, error) {
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port %q; want 1-65535", raw)
	}
	return port, nil
}
