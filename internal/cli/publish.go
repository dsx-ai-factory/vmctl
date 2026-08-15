package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
)

func (c *CLI) publish(args []string) int {
	if len(args) > 0 && (args[0] == "list" || args[0] == "ls") {
		return c.publishList(args[1:])
	}
	if len(args) != 1 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "publication is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm publish"}, {Label: "usage", Value: "vm publish <host-port>:<machine>:<guest-port>"}}})
	}
	publication, target, err := parsePublication(args[0])
	if err != nil {
		return c.fail(err)
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	machine, err := c.Store.Resolve(target)
	if err != nil {
		return c.fail(err)
	}
	if machine.State != domain.MachineRunning {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "port cannot be published for a stopped machine", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required state", Value: "running"}}, Hint: fmt.Sprintf("start the machine with 'vm start %s' and retry", machine.Name)})
	}
	if !machine.AllowEgress {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "port publishing requires an egress NIC", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Hint: "add '--allow-egress' when creating or running the machine"})
	}
	for _, existing := range machine.Publications {
		if existing.Protocol == publication.Protocol && existing.HostPort == publication.HostPort {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "host port is already published", Fields: []diagnostic.Field{{Label: "host endpoint", Value: fmt.Sprintf("%s:%d", existing.ListenAddress, existing.HostPort)}, {Label: "existing machine", Value: machine.Name}, {Label: "existing guest port", Value: strconv.Itoa(existing.GuestPort)}}, Hint: "choose another host port or remove the existing publication"})
		}
	}
	manager, ok := c.Backend.(backend.PortPublisher)
	if !ok {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "port publishing is not supported by this VM backend"})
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
		rollbackErr := manager.Unpublish(ctx, machine, publication)
		if rollbackErr == nil {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "port publication could not be saved", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "host endpoint", Value: fmt.Sprintf("%s:%d", publication.ListenAddress, publication.HostPort)}, {Label: "recovery", Value: "the runtime change was rolled back"}}, Hint: "retry the operation", Cause: err})
		}
		return c.fail(publicationStateDisagreement(machine, publication, "publish port", "port is not published", "port is published", err, rollbackErr))
	}
	fmt.Fprintf(c.Stdout, "%s:%d -> %s:%d/%s\n", publication.ListenAddress, publication.HostPort, machine.Name, publication.GuestPort, publication.Protocol)
	return 0
}

func (c *CLI) unpublish(args []string) int {
	if len(args) != 1 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "host port is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm unpublish"}, {Label: "usage", Value: "vm unpublish <host-port>[/tcp]"}}})
	}
	hostPort, err := parseHostPort(args[0])
	if err != nil {
		return c.fail(err)
	}
	if err := c.reconcileRuntimeState(); err != nil {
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
	return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "host port is not published", Fields: []diagnostic.Field{{Label: "host endpoint", Value: fmt.Sprintf("127.0.0.1:%d", hostPort)}}, Hint: "run 'vm publish list' to see active publications"})
}

func (c *CLI) publishList(args []string) int {
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm publish list", args[1:], "vm publish list [machine]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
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
	runtimeRemoved := false
	if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
		manager, ok := c.Backend.(backend.PortPublisher)
		if !ok {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "port publishing is not supported by this VM backend"}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := manager.Unpublish(ctx, machine, publication); err != nil {
			return err
		}
		runtimeRemoved = true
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
	if err != nil && runtimeRemoved {
		return publicationStateDisagreement(machine, publication, "remove port publication", "port is published", "port is not published", err)
	}
	return err
}

func publicationStateDisagreement(machine domain.Machine, publication domain.PortPublication, operation, saved, possible string, primary error, related ...error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine runtime and saved state may disagree", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "operation", Value: operation}, {Label: "host endpoint", Value: fmt.Sprintf("%s:%d", publication.ListenAddress, publication.HostPort)}, {Label: "saved state", Value: saved}, {Label: "possible runtime state", Value: possible}}, Hint: "inspect the machine before retrying", Cause: primary, Related: related}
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
		return domain.PortPublication{}, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "port publication is invalid", Fields: []diagnostic.Field{{Label: "received value", Value: raw}, {Label: "expected format", Value: "<host-port>:<machine>:<guest-port>"}}}
	}
	guestText := strings.TrimSuffix(parts[2], "/tcp")
	if strings.Contains(guestText, "/") || (guestText == parts[2] && strings.Contains(parts[2], "/")) {
		return domain.PortPublication{}, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "publication protocol is not supported", Fields: []diagnostic.Field{{Label: "received protocol", Value: strings.TrimPrefix(parts[2][strings.LastIndex(parts[2], "/"):], "/")}, {Label: "supported protocols", Value: "tcp"}}}
	}
	host, err := portNumber(parts[0], "host port")
	if err != nil {
		return domain.PortPublication{}, "", err
	}
	guest, err := portNumber(guestText, "guest port")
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
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "port publication is invalid", Fields: []diagnostic.Field{{Label: "received value", Value: raw}, {Label: "expected format", Value: "<host-port>:<guest-port>"}}}
		}
		host, err := portNumber(parts[0], "host port")
		if err != nil {
			return nil, err
		}
		guest, err := portNumber(parts[1], "guest port")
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
		protocol := ""
		if len(parts) > 1 {
			protocol = parts[len(parts)-1]
		}
		return 0, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "publication protocol is not supported", Fields: []diagnostic.Field{{Label: "received protocol", Value: protocol}, {Label: "supported protocols", Value: "tcp"}}}
	}
	return portNumber(parts[0], "host port")
}

func portNumber(raw, field string) (int, error) {
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "publication port is invalid", Fields: []diagnostic.Field{{Label: "field", Value: field}, {Label: "received value", Value: raw}, {Label: "expected range", Value: "1-65535"}}, Cause: err}
	}
	return port, nil
}
