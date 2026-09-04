// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/app"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	urfavecli "github.com/urfave/cli/v3"
)

func (c *CLI) completion(_ context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "completion shell is required", Fields: []diagnostic.Field{{Label: "usage", Value: "vm completion <bash|zsh|fish>"}}})
	}
	var script string
	switch args[0] {
	case "bash":
		script = `__vm_complete() {
  local IFS=$'\n'
  COMPREPLY=($(vm __complete "${COMP_WORDS[@]:1}"))
}
complete -F __vm_complete vm
`
	case "zsh":
		script = `#compdef vm
__vm_complete() {
  local -a replies
  replies=("${(@f)$(vm __complete ${words[2,-1]})}")
  compadd -- $replies
}
compdef __vm_complete vm
`
	case "fish":
		script = `complete -c vm -f -a '(vm __complete (commandline -opc)[2..-1])'
`
	default:
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "completion shell is not supported", Fields: []diagnostic.Field{{Label: "received shell", Value: args[0]}, {Label: "supported shells", Value: "bash, zsh, fish"}}})
	}
	c.printStdoutRaw(script)
	return 0
}

func (c *CLI) complete(ctx context.Context, args []string) int {
	if len(args) == 0 {
		c.completeCommandNames(nil, "")
		return 0
	}

	prefix := args[len(args)-1]
	if c.completeCommandNames(args[:len(args)-1], prefix) {
		return 0
	}
	if args[0] == "shell" {
		if len(args) == 3 && strings.HasPrefix("--", prefix) {
			c.printStdout("--")
			return 0
		}
		if len(args) > 2 {
			return 0
		}
	}
	service := c.completionApplicationService()
	if args[len(args)-2] == "--network" {
		response, err := service.Networks(ctx, app.CompletionRequest{})
		if err != nil {
			return c.fail(err)
		}
		for _, network := range response.Networks {
			if strings.HasPrefix(network.Name, prefix) {
				c.printStdout(network.Name)
			}
		}
		return 0
	}
	if args[len(args)-2] == "--ip" {
		response, err := service.Networks(ctx, app.CompletionRequest{})
		if err != nil {
			return c.fail(err)
		}
		for _, network := range response.Networks {
			candidate := network.Name + ":"
			if strings.HasPrefix(candidate, prefix) {
				c.printStdout(candidate)
			}
		}
		return 0
	}
	switch args[0] {
	case "start", "stop", "restart", "kill", "pause", "unpause", "rm", "clone", "shell", "health", "inspect", "logs":
		response, err := service.Machines(ctx, app.CompletionRequest{})
		if err != nil {
			return c.fail(err)
		}
		for _, machine := range response.Machines {
			if strings.HasPrefix(strings.ToLower(machine.ID), strings.ToLower(prefix)) {
				c.printStdout(machine.ID)
			}
		}
	case "publish":
		if len(args) == 3 && (args[1] == "list" || args[1] == "ls") {
			response, err := service.Machines(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, machine := range response.Machines {
				if strings.HasPrefix(machine.Name, prefix) {
					c.printStdout(machine.Name)
				}
			}
		}
	case "machine":
		if len(args) == 3 && args[1] == "console" {
			response, err := service.Machines(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, machine := range response.Machines {
				if strings.HasPrefix(machine.Name, prefix) || strings.HasPrefix(strings.ToLower(machine.ID), strings.ToLower(prefix)) {
					c.printStdout(machine.Name)
				}
			}
		}
	case "unpublish":
		response, err := service.Machines(ctx, app.CompletionRequest{})
		if err != nil {
			return c.fail(err)
		}
		for _, machine := range response.Machines {
			for _, publication := range machine.Publications {
				candidate := fmt.Sprintf("%d/%s", publication.HostPort, publication.Protocol)
				if strings.HasPrefix(candidate, prefix) {
					c.printStdout(candidate)
				}
			}
		}
	case "run":
		response, err := service.Images(ctx, app.CompletionRequest{})
		if err != nil {
			return c.fail(err)
		}
		for _, image := range response.Images {
			if image.Current && strings.HasPrefix(image.Tag, prefix) {
				c.printStdout(image.Tag)
			}
		}
	case "image":
		if args[1] == "rm" || args[1] == "export" || args[1] == "push" || args[1] == "tag" {
			response, err := service.Images(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, image := range response.Images {
				if strings.HasPrefix(strings.ToLower(image.Hash), strings.ToLower(prefix)) {
					c.printStdout(image.Hash)
				}
				if strings.HasPrefix(image.Tag, prefix) {
					c.printStdout(image.Tag)
				}
			}
		}
	case "rmi", "push", "tag":
		response, err := service.Images(ctx, app.CompletionRequest{})
		if err != nil {
			return c.fail(err)
		}
		for _, image := range response.Images {
			if strings.HasPrefix(strings.ToLower(image.Hash), strings.ToLower(prefix)) {
				c.printStdout(image.Hash)
			}
			if strings.HasPrefix(image.Tag, prefix) {
				c.printStdout(image.Tag)
			}
		}
	case "stack":
		if len(args) == 3 && (args[1] == "inspect" || args[1] == "down" || args[1] == "rm") {
			stackService := c.stackApplicationService()
			if stackService.ListDeployments == nil {
				return c.fail(unavailableCompletion("stacks"))
			}
			response, err := stackService.ListDeployments(ctx, app.StackCatalogRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, deployment := range response.Stacks {
				if strings.HasPrefix(deployment.Registration.Name, prefix) {
					c.printStdout(deployment.Registration.Name)
				}
			}
		}
	case "network":
		if len(args) == 4 && args[1] == "link" && (args[2] == "create" || args[2] == "inspect" || args[2] == "reconcile" || args[2] == "remove") {
			response, err := service.Networks(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, network := range response.Networks {
				if strings.HasPrefix(network.Name, prefix) || strings.HasPrefix(strings.ToLower(network.ID), strings.ToLower(prefix)) {
					c.printStdout(network.Name)
				}
			}
			return 0
		}
		if len(args) == 4 && args[1] == "pair" && (args[2] == "offer" || args[2] == "accept" || args[2] == "complete") {
			response, err := service.Networks(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, network := range response.Networks {
				if strings.HasPrefix(network.Name, prefix) || strings.HasPrefix(strings.ToLower(network.ID), strings.ToLower(prefix)) {
					c.printStdout(network.Name)
				}
			}
			return 0
		}
		if len(args) == 3 && (args[1] == "destroy" || args[1] == "export" || args[1] == "unexport" || args[1] == "inspect") {
			response, err := service.Networks(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, network := range response.Networks {
				if strings.HasPrefix(network.Name, prefix) || strings.HasPrefix(strings.ToLower(network.ID), strings.ToLower(prefix)) {
					c.printStdout(network.Name)
				}
			}
		}
		if len(args) == 3 && (args[1] == "attach" || args[1] == "detach") {
			response, err := service.Networks(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, network := range response.Networks {
				if strings.HasPrefix(network.Name, prefix) || strings.HasPrefix(strings.ToLower(network.ID), strings.ToLower(prefix)) {
					c.printStdout(network.Name)
				}
			}
			return 0
		}
		if len(args) == 4 && (args[1] == "attach" || args[1] == "detach") {
			response, err := service.Machines(ctx, app.CompletionRequest{})
			if err != nil {
				return c.fail(err)
			}
			for _, machine := range response.Machines {
				if strings.HasPrefix(machine.Name, prefix) || strings.HasPrefix(strings.ToLower(machine.ID), strings.ToLower(prefix)) {
					c.printStdout(machine.Name)
				}
			}
		}
	}
	return 0
}

func (c *CLI) completionApplicationService() app.CompletionService {
	service := c.application.Completion
	if service.Machines == nil {
		service.Machines = func(context.Context, app.CompletionRequest) (app.MachineCompletions, error) {
			return app.MachineCompletions{}, unavailableCompletion("machines")
		}
	}
	if service.Images == nil {
		service.Images = func(context.Context, app.CompletionRequest) (app.ImageCompletions, error) {
			return app.ImageCompletions{}, unavailableCompletion("images")
		}
	}
	if service.Networks == nil {
		service.Networks = func(context.Context, app.CompletionRequest) (app.NetworkCompletions, error) {
			return app.NetworkCompletions{}, unavailableCompletion("networks")
		}
	}
	return service
}

func unavailableCompletion(resource string) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "completion capability is unavailable", Fields: []diagnostic.Field{{Label: "resource", Value: resource}}}
}

func (c *CLI) completeCommandNames(path []string, prefix string) bool {
	command := commandAtPath(c.harness(), path)
	if command == nil {
		return false
	}
	var names []string
	for _, child := range command.Commands {
		if !child.Hidden {
			names = append(names, child.Names()...)
		}
	}
	if len(names) == 0 {
		return false
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			c.printStdout(name)
		}
	}
	return true
}

func commandAtPath(root *urfavecli.Command, path []string) *urfavecli.Command {
	current := root
	for _, name := range path {
		var next *urfavecli.Command
		for _, child := range current.Commands {
			if child.HasName(name) {
				next = child
				break
			}
		}
		if next == nil {
			return nil
		}
		current = next
	}
	return current
}
