// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/nvidia-dev/vmctl/internal/architecture"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/firmwareartifact"
	"github.com/nvidia-dev/vmctl/internal/ociregistry"
	urfavecli "github.com/urfave/cli/v3"
)

func (c *CLI) firmwareCommand() *urfavecli.Command {
	return &urfavecli.Command{Name: "firmware", Usage: "pull, publish, and list reusable firmware packages", OnUsageError: frameworkUsageError, Commands: []*urfavecli.Command{
		commandLeaf("pull", "download a boot firmware package", "<registry/repository[:tag|@digest]>", func(ctx context.Context, cmd *urfavecli.Command) int {
			return c.firmwarePull(ctx, cmd.Args().Slice(), cmd.String("arch"))
		}, &urfavecli.StringFlag{Name: "arch", Usage: "guest architecture (defaults to host)", Value: "host"}),
		commandLeaf("push", "publish prebuilt firmware packages", "<directory|digest> <registry/repository:tag>", func(ctx context.Context, cmd *urfavecli.Command) int {
			return c.firmwarePush(ctx, cmd.Args().Slice(), cmd.Bool("replace"))
		}, boolOption("replace", "replace an existing remote tag")),
		commandLeaf("list", "list local packages or published versions in a repository", "[registry/repository]", func(ctx context.Context, cmd *urfavecli.Command) int {
			return c.firmwareList(ctx, cmd.Args().Slice(), cmd.Bool("json"))
		}, boolOption("json", "print complete package metadata as JSON")),
	}}
}

func (c *CLI) firmwareUnavailable() int {
	return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "firmware package management is unavailable"})
}

func (c *CLI) firmwarePull(ctx context.Context, args []string, arch string) int {
	const command = "vm firmware pull"
	if len(args) != 1 {
		return c.usageFail(requiredInput("remote firmware reference", command, command+" <registry/repository[:tag|@digest]>"))
	}
	ref, err := ociregistry.ParseReference(args[0], false)
	if err != nil {
		return c.usageFail(firmwareartifact.Invalid("firmware registry reference is invalid", err))
	}
	if c.application.FirmwarePackages == nil {
		return c.firmwareUnavailable()
	}
	guest, err := architecture.Resolve(arch, runtime.GOARCH)
	if err != nil {
		return c.usageFail(firmwareartifact.Invalid("firmware guest architecture is invalid", err))
	}
	entry, err := c.application.FirmwarePackages.ForArchitecture(guest).Pull(ctx, ref)
	if err != nil {
		return c.fail(err)
	}
	if err := c.writeStdout("%s\n", entry.Digest); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) firmwarePush(ctx context.Context, args []string, replace bool) int {
	const command = "vm firmware push"
	if len(args) != 2 {
		return c.usageFail(requiredInput("package and remote reference", command, command+" <directory|digest> <registry/repository:tag> [--replace]"))
	}
	ref, err := ociregistry.ParseReference(args[1], true)
	if err != nil {
		return c.usageFail(firmwareartifact.Invalid("firmware registry reference is invalid", err))
	}
	if c.application.FirmwarePackages == nil {
		return c.firmwareUnavailable()
	}
	source := args[0]
	if !firmwareartifact.ValidDigest(source) && !filepath.IsAbs(source) {
		directory, err := c.currentWorkingDirectory()
		if err != nil {
			return c.fail(err)
		}
		source = filepath.Join(directory, source)
	}
	digest, err := c.application.FirmwarePackages.Push(ctx, source, ref, replace)
	if err != nil {
		return c.fail(err)
	}
	if err := c.writeStdout("%s\n", digest); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) firmwareList(ctx context.Context, args []string, asJSON bool) int {
	const command = "vm firmware list"
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments(command, args[1:], command+" [registry/repository] [--json]"))
	}
	if c.application.FirmwarePackages == nil {
		return c.firmwareUnavailable()
	}
	var entries []firmwareartifact.Entry
	var err error
	if len(args) == 0 {
		entries, err = c.application.FirmwarePackages.List(ctx)
	} else {
		ref, parseErr := ociregistry.ParseReference(args[0], false)
		if parseErr != nil {
			return c.usageFail(firmwareartifact.Invalid("firmware repository is invalid", parseErr))
		}
		if ref.Context().Name() != args[0] {
			return c.usageFail(firmwareartifact.Invalid("firmware list requires a repository without a tag or digest", nil))
		}
		entries, err = c.application.FirmwarePackages.ListRemote(ctx, ref.Context())
	}
	if err != nil {
		return c.fail(err)
	}
	if asJSON {
		return c.deviceJSON(entries)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	c.printTable(w, "NAME\tVERSION\tGUEST\tMACHINES\tDIGEST\tREFERENCE")
	for _, entry := range entries {
		m := entry.Metadata
		c.printTablef(w, "%s\t%s\t%s\t%s\t%s\t%s\n", m.Name, m.Version, m.Platform.Architecture, strings.Join(m.GuestMachines, ","), entry.Digest, entry.Reference)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}
