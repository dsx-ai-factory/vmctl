// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/nvidia-dev/vmctl/internal/app"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func (c *CLI) publish(ctx context.Context, args []string) int {
	if len(args) > 0 && args[0] == "list" {
		return c.publishList(ctx, args[1:])
	}
	if len(args) != 1 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "publication is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm publish"}, {Label: "usage", Value: "vm publish <host-port>:<machine>:<guest-port>"}}})
	}
	publication, target, err := parsePublication(args[0])
	if err != nil {
		return c.fail(err)
	}
	service := c.machineApplicationService()
	if service.Publish == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine publish capability is unavailable"})
	}
	response, err := service.Publish(ctx, app.PublishMachinePortRequest{Target: target, Publication: publication})
	if err != nil {
		return c.fail(err)
	}
	result := response.Result
	c.printStdoutf("%s:%d -> %s:%d/%s\n", result.Publication.ListenAddress, result.Publication.HostPort, result.Machine.Name, result.Publication.GuestPort, result.Publication.Protocol)
	return 0
}

func (c *CLI) unpublish(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "host port is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm unpublish"}, {Label: "usage", Value: "vm unpublish <host-port>[/tcp]"}}})
	}
	hostPort, err := parseHostPort(args[0])
	if err != nil {
		return c.fail(err)
	}
	service := c.machineApplicationService()
	if service.Unpublish == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine unpublish capability is unavailable"})
	}
	response, err := service.Unpublish(ctx, app.UnpublishMachinePortRequest{HostPort: hostPort})
	if err != nil {
		return c.fail(err)
	}
	result := response.Result
	c.printStdoutf("%s:%d/%s\n", result.Publication.ListenAddress, result.Publication.HostPort, result.Publication.Protocol)
	return 0
}

func (c *CLI) publishList(ctx context.Context, args []string) int {
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm publish list", args[1:], "vm publish list [machine]"))
	}
	target := ""
	if len(args) == 1 {
		target = args[0]
	}
	service := c.machineApplicationService()
	if service.ListPublications == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine publication list capability is unavailable"})
	}
	response, err := service.ListPublications(ctx, app.ListMachinePublicationsRequest{Target: target})
	if err != nil {
		return c.fail(err)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	c.printTable(w, "HOST\tMACHINE\tGUEST\tPROTOCOL")
	for _, result := range response.Results {
		publication := result.Publication
		c.printTablef(w, "%s:%d\t%s\t%d\t%s\n", publication.ListenAddress, publication.HostPort, result.Machine.Name, publication.GuestPort, publication.Protocol)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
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
