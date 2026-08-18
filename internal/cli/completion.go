package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
)

var commands = []string{
	"build", "clone", "completion", "create", "destroy", "doctor", "freeze",
	"health", "host", "image", "images", "inspect", "kill", "list", "network", "profile", "profiles", "publish", "run", "shell", "stack", "start", "stop", "unfreeze", "unpublish", "version",
}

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
	fmt.Fprint(c.Stdout, script)
	return 0
}

func (c *CLI) complete(ctx context.Context, args []string) int {
	if len(args) == 0 {
		for _, command := range commands {
			fmt.Fprintln(c.Stdout, command)
		}
		return 0
	}
	if len(args) == 1 {
		for _, command := range commands {
			if strings.HasPrefix(command, args[0]) {
				fmt.Fprintln(c.Stdout, command)
			}
		}
		return 0
	}

	prefix := args[len(args)-1]
	if args[0] == "shell" {
		if len(args) == 3 && strings.HasPrefix("--", prefix) {
			fmt.Fprintln(c.Stdout, "--")
			return 0
		}
		if len(args) > 2 {
			return 0
		}
	}
	if args[len(args)-2] == "--network" {
		networks, err := c.Store.ListNetworks(ctx)
		if err != nil {
			return 0
		}
		for _, network := range networks {
			if strings.HasPrefix(network.Name, prefix) {
				fmt.Fprintln(c.Stdout, network.Name)
			}
		}
		return 0
	}
	if args[len(args)-2] == "--ip" {
		networks, err := c.Store.ListNetworks(ctx)
		if err != nil {
			return 0
		}
		for _, network := range networks {
			candidate := network.Name + ":"
			if strings.HasPrefix(candidate, prefix) {
				fmt.Fprintln(c.Stdout, candidate)
			}
		}
		return 0
	}
	if args[len(args)-2] == "--profile" {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		definitions, err := c.Profiles.List(ctx)
		if err != nil {
			return 0
		}
		for _, definition := range definitions {
			if strings.HasPrefix(definition.Name, prefix) {
				fmt.Fprintln(c.Stdout, definition.Name)
			}
		}
		return 0
	}

	switch args[0] {
	case "profile":
		if len(args) == 2 {
			for _, command := range []string{"build", "inspect", "list", "ls"} {
				if strings.HasPrefix(command, prefix) {
					fmt.Fprintln(c.Stdout, command)
				}
			}
			return 0
		}
		if len(args) == 3 && (args[1] == "build" || args[1] == "inspect") {
			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			definitions, err := c.Profiles.List(ctx)
			if err != nil {
				return 0
			}
			for _, definition := range definitions {
				if definition.Suite != "" && strings.HasPrefix(definition.Name, prefix) {
					fmt.Fprintln(c.Stdout, definition.Name)
				}
			}
		}
	case "start", "stop", "kill", "freeze", "unfreeze", "destroy", "clone", "shell", "health", "inspect":
		machines, err := c.Store.List(ctx)
		if err != nil {
			return 0
		}
		for _, machine := range machines {
			if strings.HasPrefix(strings.ToLower(machine.ID), strings.ToLower(prefix)) {
				fmt.Fprintln(c.Stdout, machine.ID)
			}
		}
	case "publish":
		if len(args) == 2 {
			for _, command := range []string{"list", "ls"} {
				if strings.HasPrefix(command, prefix) {
					fmt.Fprintln(c.Stdout, command)
				}
			}
			return 0
		}
		if len(args) == 3 && (args[1] == "list" || args[1] == "ls") {
			machines, err := c.Store.List(ctx)
			if err != nil {
				return 0
			}
			for _, machine := range machines {
				if strings.HasPrefix(machine.Name, prefix) {
					fmt.Fprintln(c.Stdout, machine.Name)
				}
			}
		}
	case "unpublish":
		machines, err := c.Store.List(ctx)
		if err != nil {
			return 0
		}
		for _, machine := range machines {
			for _, publication := range machine.Publications {
				candidate := fmt.Sprintf("%d/%s", publication.HostPort, publication.Protocol)
				if strings.HasPrefix(candidate, prefix) {
					fmt.Fprintln(c.Stdout, candidate)
				}
			}
		}
	case "run":
		images, err := c.Store.ListImages(ctx)
		if err != nil {
			return 0
		}
		for _, image := range images {
			if image.Current && strings.HasPrefix(image.Tag, prefix) {
				fmt.Fprintln(c.Stdout, image.Tag)
			}
		}
	case "image", "images":
		if len(args) == 2 {
			for _, command := range []string{"delete", "export", "import", "list", "login", "logout", "ls", "pull", "push", "prune", "rm"} {
				if strings.HasPrefix(command, prefix) {
					fmt.Fprintln(c.Stdout, command)
				}
			}
			return 0
		}
		if args[1] == "delete" || args[1] == "rm" || args[1] == "export" || args[1] == "push" {
			images, err := c.Store.ListImages(ctx)
			if err != nil {
				return 0
			}
			for _, image := range images {
				if strings.HasPrefix(strings.ToLower(image.Hash), strings.ToLower(prefix)) {
					fmt.Fprintln(c.Stdout, image.Hash)
				}
				if strings.HasPrefix(image.Tag, prefix) {
					fmt.Fprintln(c.Stdout, image.Tag)
				}
			}
		}
	case "network":
		if len(args) == 2 {
			for _, command := range []string{"create", "destroy", "export", "unexport", "hide", "inspect", "list", "pair", "reconcile"} {
				if strings.HasPrefix(command, prefix) {
					fmt.Fprintln(c.Stdout, command)
				}
			}
			return 0
		}
		if len(args) == 3 && args[1] == "pair" {
			for _, command := range []string{"accept", "cancel", "complete", "decode", "endpoints", "inspect", "list", "ls", "offer", "reconcile", "remove", "rm"} {
				if strings.HasPrefix(command, prefix) {
					fmt.Fprintln(c.Stdout, command)
				}
			}
			return 0
		}
		if len(args) == 4 && args[1] == "pair" && (args[2] == "offer" || args[2] == "accept" || args[2] == "complete") {
			networks, err := c.Store.ListNetworks(ctx)
			if err != nil {
				return 0
			}
			for _, network := range networks {
				if strings.HasPrefix(network.Name, prefix) || strings.HasPrefix(strings.ToLower(network.ID), strings.ToLower(prefix)) {
					fmt.Fprintln(c.Stdout, network.Name)
				}
			}
			return 0
		}
		if len(args) == 3 && (args[1] == "destroy" || args[1] == "export" || args[1] == "unexport" || args[1] == "hide" || args[1] == "inspect") {
			networks, err := c.Store.ListNetworks(ctx)
			if err != nil {
				return 0
			}
			for _, network := range networks {
				if strings.HasPrefix(network.Name, prefix) || strings.HasPrefix(strings.ToLower(network.ID), strings.ToLower(prefix)) {
					fmt.Fprintln(c.Stdout, network.Name)
				}
			}
		}
	case "stack":
		if len(args) == 2 {
			for _, command := range []string{"build", "config", "down", "ps", "stop", "up", "validate"} {
				if strings.HasPrefix(command, prefix) {
					fmt.Fprintln(c.Stdout, command)
				}
			}
		}
	case "host":
		if len(args) == 2 {
			for _, command := range []string{"deps", "setup"} {
				if strings.HasPrefix(command, prefix) {
					fmt.Fprintln(c.Stdout, command)
				}
			}
		}
	}
	return 0
}
