// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/devicepackage"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/ociregistry"
	urfavecli "github.com/urfave/cli/v3"
)

func (c *CLI) devicesCommand() *urfavecli.Command {
	return &urfavecli.Command{Name: "devices", Usage: "build, pull, publish, and list reusable device packages", OnUsageError: frameworkUsageError, Commands: []*urfavecli.Command{
		commandLeaf("build", "compile a device's Go main package into the local package cache", "<directory>", func(ctx context.Context, cmd *urfavecli.Command) int {
			return c.devicesBuild(ctx, cmd.Args().Slice(), cmd.String("tag"), cmd.String("version"))
		}, stringOption("tag", "", "also record the package under this local registry/repository:tag reference", "t"),
			stringOption("version", "", "release version recorded in the package metadata (default "+devicepackage.DevelopmentVersion+")")),
		leaf("pull", "download the device package for this host", "<registry/repository[:tag|@digest]>", c.devicesPull),
		commandLeaf("push", "publish prebuilt device packages", "<directory|digest> <registry/repository:tag>", func(ctx context.Context, cmd *urfavecli.Command) int {
			return c.devicesPush(ctx, cmd.Args().Slice(), cmd.Bool("replace"))
		}, boolOption("replace", "replace an existing remote tag")),
		commandLeaf("list", "list local packages or published versions in a repository", "[registry/repository]", func(ctx context.Context, cmd *urfavecli.Command) int {
			return c.devicesList(ctx, cmd.Args().Slice(), cmd.Bool("json"))
		}, boolOption("json", "print complete package metadata as JSON")),
	}}
}

func (c *CLI) devicesUnavailable() int {
	return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device package management is unavailable"})
}

func (c *CLI) devicesBuild(ctx context.Context, args []string, tag, version string) int {
	const command = "vm devices build"
	if len(args) != 1 {
		return c.usageFail(requiredInput("device source directory", command, command+" <directory> [--tag registry/repository:tag] [--version version]"))
	}
	request := devicepackage.BuildRequest{Source: args[0], Version: version}
	if tag != "" {
		ref, err := ociregistry.ParseReference(tag, true)
		if err != nil {
			return c.usageFail(deviceartifact.Invalid("device registry reference is invalid", err))
		}
		request.Reference = ref
	}
	if c.application.DevicePackages == nil {
		return c.devicesUnavailable()
	}
	if !filepath.IsAbs(request.Source) {
		directory, err := c.currentWorkingDirectory()
		if err != nil {
			return c.fail(err)
		}
		request.Source = filepath.Join(directory, request.Source)
	}
	entry, err := c.application.DevicePackages.Build(ctx, request)
	if err != nil {
		return c.fail(err)
	}
	if err := c.writeStdout("%s\n", entry.Digest); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) devicesPull(ctx context.Context, args []string) int {
	const command = "vm devices pull"
	if len(args) != 1 {
		return c.usageFail(requiredInput("remote device reference", command, command+" <registry/repository[:tag|@digest]>"))
	}
	ref, err := ociregistry.ParseReference(args[0], false)
	if err != nil {
		return c.usageFail(deviceartifact.Invalid("device registry reference is invalid", err))
	}
	if c.application.DevicePackages == nil {
		return c.devicesUnavailable()
	}
	entry, err := c.application.DevicePackages.Pull(ctx, ref)
	if err != nil {
		return c.fail(err)
	}
	if err := c.writeStdout("%s\n", entry.Digest); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) devicesPush(ctx context.Context, args []string, replace bool) int {
	const command = "vm devices push"
	if len(args) != 2 {
		return c.usageFail(requiredInput("package and remote reference", command, command+" <directory|digest> <registry/repository:tag> [--replace]"))
	}
	ref, err := ociregistry.ParseReference(args[1], true)
	if err != nil {
		return c.usageFail(deviceartifact.Invalid("device registry reference is invalid", err))
	}
	if c.application.DevicePackages == nil {
		return c.devicesUnavailable()
	}
	source := args[0]
	if !deviceartifact.ValidDigest(source) && !filepath.IsAbs(source) {
		directory, err := c.currentWorkingDirectory()
		if err != nil {
			return c.fail(err)
		}
		source = filepath.Join(directory, source)
	}
	digest, err := c.application.DevicePackages.Push(ctx, source, ref, replace)
	if err != nil {
		return c.fail(err)
	}
	if err := c.writeStdout("%s\n", digest); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) devicesList(ctx context.Context, args []string, asJSON bool) int {
	const command = "vm devices list"
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments(command, args[1:], command+" [registry/repository] [--json]"))
	}
	if c.application.DevicePackages == nil {
		return c.devicesUnavailable()
	}
	var entries []deviceartifact.Entry
	var err error
	if len(args) == 0 {
		entries, err = c.application.DevicePackages.List(ctx)
	} else {
		ref, parseErr := ociregistry.ParseReference(args[0], false)
		if parseErr != nil {
			return c.usageFail(deviceartifact.Invalid("device repository is invalid", parseErr))
		}
		if ref.Context().Name() != args[0] {
			return c.usageFail(deviceartifact.Invalid("device list requires a repository without a tag or digest", nil))
		}
		entries, err = c.application.DevicePackages.ListRemote(ctx, ref.Context())
	}
	if err != nil {
		return c.fail(err)
	}
	if asJSON {
		return c.deviceJSON(entries)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	c.printTable(w, "NAME\tVERSION\tHOST\tABI\tQEMU\tDIGEST\tREFERENCE")
	for _, entry := range entries {
		m := entry.Metadata
		c.printTablef(w, "%s\t%s\t%s/%s/%s\t%d\t%s\t%s\t%s\n", m.Name, m.Version, m.Platform.OS, m.Platform.Architecture, m.Platform.Variant, m.Runtime.NativeABI, strings.Join(m.Runtime.QEMU, ","), entry.Digest, entry.Reference)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}
