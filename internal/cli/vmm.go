// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/nativeqemu"
	urfavecli "github.com/urfave/cli/v3"
)

// These operations belong to the invoking user. They do not need a running
// daemon or an open state database. Only use changes a state's selection.
func (c *CLI) vmmCommand() *urfavecli.Command {
	return &urfavecli.Command{
		Name: "vmm", Usage: "manage QEMU builds for native devices", OnUsageError: frameworkUsageError,
		Action: c.localAction(actionFor(func(_ context.Context, args []string) int {
			if len(args) == 0 {
				return c.usageFail(requiredInput("VMM command", "vm vmm", "vm vmm <list|install|use|build>"))
			}
			return c.usageFail(unknownSubcommand("vmm", args[0], "list, install, use, or build"))
		})),
		Commands: []*urfavecli.Command{
			c.localActions(commandLeaf("list", "list known builds for this host and state directory", "", c.vmmList,
				boolOption("installed", "show only installed builds"), outputFormatFlag("text"))),
			c.localActions(commandLeaf("install", "install a checksummed prebuilt archive without activating it", "[BUILD_ID]", c.vmmInstall,
				stringOption("mirror", "", "URL of the host's runtime tar.gz archive"), stringOption("sha256", "", "expected SHA-256 of the archive"), outputFormatFlag("text"))),
			c.localActions(outputCommand("use", "select a build for new starts or clear the selection", "BUILD_ID|default", "text", c.vmmUse)),
			c.localProcessActions(outputCommand("build", "build this vm revision's QEMU recipe into the user registry", "", "text", c.vmmBuild)),
		},
	}
}

func (c *CLI) vmmList(_ context.Context, cmd *urfavecli.Command) int {
	format := cmd.String("format")
	if err := validateOutputFormat(cmd.FullName(), format); err != nil {
		return c.usageFail(err)
	}
	if cmd.Args().Present() {
		return c.usageFail(unexpectedArguments(cmd.FullName(), cmd.Args().Slice(), "vm vmm list [--installed] [--format text|json]"))
	}
	stateDir, err := c.selectedStateDirectory()
	if err != nil {
		return c.fail(err)
	}
	rows, err := nativeqemu.ListBuilds(stateDir, c.VMDConfig.VMMBuildID, c.VMDConfig.QEMURuntimePath, c.VMDConfig.QEMURuntimeBuildID)
	if err != nil {
		return c.fail(err)
	}
	if cmd.Bool("installed") {
		rows = slices.DeleteFunc(rows, func(row nativeqemu.Build) bool { return !row.Installed })
	}
	if format == "json" {
		type buildRow struct {
			nativeqemu.Build
			Problem string `json:"problem,omitempty"`
		}
		out := make([]buildRow, len(rows))
		for i, row := range rows {
			out[i].Build = row
			if row.Problem != nil {
				out[i].Problem = row.Problem.Error()
			}
		}
		return c.writeJSON(out)
	}
	table := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	header := "BUILD ID\tQEMU\tINSTALLED\tDEFAULT\tACTIVE\tPROJECT"
	if slices.ContainsFunc(rows, func(row nativeqemu.Build) bool { return row.Problem != nil }) {
		header += "\tPROBLEM"
	}
	c.printTable(table, header)
	for _, row := range rows {
		problem := ""
		if row.Problem != nil {
			problem = "\t" + strings.ReplaceAll(row.Problem.Error(), "\n  ", ", ")
		}
		c.printTablef(table, "%s\t%s\t%t\t%t\t%t\t%t%s\n", row.ID, row.Version, row.Installed, row.Default, row.Active, row.Project, problem)
	}
	if err := table.Flush(); err != nil {
		return c.fail(outputWriteError("standard output", err))
	}
	return 0
}

func (c *CLI) vmmInstall(ctx context.Context, cmd *urfavecli.Command) int {
	format := cmd.String("format")
	if err := validateOutputFormat(cmd.FullName(), format); err != nil {
		return c.usageFail(err)
	}
	if cmd.Args().Len() > 1 {
		return c.usageFail(unexpectedArguments(cmd.FullName(), cmd.Args().Slice()[1:], "vm vmm install [BUILD_ID] [--mirror URL --sha256 SHA256]"))
	}
	if _, err := c.selectedStateDirectory(); err != nil {
		return c.fail(err)
	}
	id := c.VMDConfig.VMMBuildID
	if cmd.Args().Present() {
		id = cmd.Args().First()
	} else if id == "" {
		id = nativeqemu.DefaultBuildID()
	}
	mirror, digest := c.VMDConfig.QEMUPrebuiltURL, c.VMDConfig.QEMUPrebuiltSHA256
	if cmd.IsSet("mirror") || cmd.IsSet("sha256") {
		mirror, digest = cmd.String("mirror"), cmd.String("sha256")
	}
	if mirror == "" || digest == "" {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "VMM installation requires an archive URL and checksum",
			Hint: "provide --mirror URL and --sha256 SHA256 together or set both native-qemu prebuilt options in .vm.cfg"})
	}
	path, err := nativeqemu.InstallUserArchive(ctx, id, mirror, digest)
	if err != nil {
		return c.fail(err)
	}
	return c.vmmInstalled(format, path)
}

func (c *CLI) vmmBuild(ctx context.Context, args []string, format string) int {
	if len(args) > 0 {
		return c.usageFail(unexpectedArguments(c.command, args, "vm vmm build [--format text|json]"))
	}
	build := c.hostApplicationService().BuildQEMU
	if build == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "QEMU build service is unavailable"})
	}
	root, err := nativeqemu.UserRoot()
	if err != nil {
		return c.fail(err)
	}
	path, err := build(ctx, root)
	if err != nil {
		return c.fail(err)
	}
	return c.vmmInstalled(format, path)
}

func (c *CLI) vmmInstalled(format, path string) int {
	if format == "json" {
		return c.writeJSON(map[string]string{"build_id": filepath.Base(path), "directory": path})
	}
	c.printStdout(path)
	return 0
}

func (c *CLI) vmmUse(ctx context.Context, args []string, format string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("build ID or default", c.command, "vm vmm use BUILD_ID|default"))
	}
	dir, err := c.selectedStateDirectory()
	if err != nil {
		return c.fail(err)
	}
	id := args[0]
	if id == "default" {
		id = ""
	} else if _, _, err := nativeqemu.ResolvePin(ctx, id, c.VMDConfig.QEMURuntimePath, c.VMDConfig.QEMURuntimeBuildID); err != nil {
		return c.fail(err)
	}
	if err := nativeqemu.SetActiveBuildID(dir, id); err != nil {
		return c.fail(err)
	}
	if format == "json" {
		return c.writeJSON(map[string]string{"active_build_id": id, "state_dir": dir})
	}
	c.printStdout(args[0])
	return 0
}
