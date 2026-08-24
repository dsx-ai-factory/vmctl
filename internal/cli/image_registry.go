// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strings"

	"github.com/awrenn/vm/internal/app"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/ociregistry"
)

func (c *CLI) imageLogin(ctx context.Context, args []string, username string, passwordStdin bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("registry host", "vm image login", "vm image login <registry> --username <user> --password-stdin"))
	}
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm image login", []string{args[1]}, "vm image login <registry> --username <user> --password-stdin"))
	}
	registryHost := args[0]
	if username == "" {
		return c.usageFail(requiredInput("registry username", "vm image login", "vm image login <registry> --username <user> --password-stdin"))
	}
	if strings.ContainsAny(username, "\x00\r\n") {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "registry username is invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm image login"}, {Label: "expected", Value: "one non-empty line"}}})
	}
	registry, err := ociregistry.ParseRegistry(registryHost)
	if err != nil {
		return c.usageFail(registryInputError("vm image login", registryHost, err))
	}
	if !passwordStdin {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "registry secret source is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm image login"}, {Label: "expected option", Value: "--password-stdin"}}, Hint: "pipe the registry token or password through standard input"})
	}
	service := c.imageApplicationService()
	if service.Login == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image registry login capability is unavailable"})
	}
	result, err := service.Login(ctx, app.LoginImageRegistryRequest{Registry: registry.Name(), Username: username, Secret: c.Stdin})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(result.Registry)
	return 0
}

func (c *CLI) imageLogout(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("registry host", "vm image logout", "vm image logout <registry>"))
	}
	registry, err := ociregistry.ParseRegistry(args[0])
	if err != nil {
		return c.usageFail(registryInputError("vm image logout", args[0], err))
	}
	service := c.imageApplicationService()
	if service.Logout == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image registry logout capability is unavailable"})
	}
	result, err := service.Logout(ctx, app.LogoutImageRegistryRequest{Registry: registry.Name()})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(result.Registry)
	return 0
}

func (c *CLI) imagePush(ctx context.Context, args []string, replace bool) int {
	if len(args) < 2 {
		return c.usageFail(requiredInput("image and remote reference", "vm image push", "vm image push <name|hash> <registry/repository:tag> [--replace]"))
	}
	if len(args) > 2 {
		return c.usageFail(unexpectedArguments("vm image push", []string{args[2]}, "vm image push <name|hash> <registry/repository:tag> [--replace]"))
	}
	target, rawReference := args[0], args[1]
	reference, err := ociregistry.ParseReference(rawReference, true)
	if err != nil {
		return c.usageFail(registryInputError("vm image push", rawReference, err))
	}
	service := c.imageApplicationService()
	if service.Push == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image push capability is unavailable"})
	}
	response, err := service.Push(ctx, app.PushImageRequest{Target: target, Reference: reference, Replace: replace})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(response.Metadata.ManifestDigest)
	return 0
}

func (c *CLI) imagePull(ctx context.Context, args []string, tag string, replace bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("remote image reference", "vm image pull", "vm image pull <registry/repository:tag|@digest> [--tag <name>] [--replace]"))
	}
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm image pull", []string{args[1]}, "vm image pull <registry/repository:tag|@digest> [--tag <name>] [--replace]"))
	}
	rawReference := args[0]
	reference, err := ociregistry.ParseReference(rawReference, false)
	if err != nil {
		return c.usageFail(registryInputError("vm image pull", rawReference, err))
	}
	service := c.imageApplicationService()
	if service.Pull == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image pull capability is unavailable"})
	}
	result, err := service.Pull(ctx, app.PullImageRequest{Reference: reference, Tag: tag, Replace: replace})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(result.Image.Hash)
	return 0
}

func (c *CLI) registryTransferService() ociregistry.TransferService {
	return ociregistry.NewTransferService(c.Store.Dir(), c.imageService())
}

func registryInputError(command, received string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "registry reference is invalid", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "received reference", Value: received}, {Label: "problem", Value: cause.Error()}}, Cause: cause}
}
