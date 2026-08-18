package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"text/tabwriter"

	vmprofile "github.com/awrenn/vm/internal/profile"
)

func (c *CLI) profile(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return c.profileList(ctx, nil)
	}
	return c.usageFail(unknownSubcommand("profile", args[0], "build, inspect, list, or ls"))
}

func (c *CLI) profiles(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm profiles", args, "vm profiles"))
	}
	return c.profileList(ctx, nil)
}

func (c *CLI) profileList(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm profile list", args, "vm profile list"))
	}
	entries, err := c.profileCatalogService().List(ctx)
	if err != nil {
		return c.fail(err)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tIMAGE\tVERSION\tSTATUS\tDESCRIPTION")
	for _, entry := range entries {
		definition := entry.Definition
		imageName, version := "-", "-"
		if definition.Image.Name != "" {
			imageName = definition.Image.Name
			if entry.Image != nil {
				version = fmt.Sprintf("v%d", entry.Image.Version)
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", definition.Name, imageName, version, entry.Status, definition.Description)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) profileInspect(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("profile", "vm profile inspect", "vm profile inspect <suite/profile>"))
	}
	definition, err := c.profileCatalogService().Inspect(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	data, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, string(data))
	return 0
}

func (c *CLI) profileBuild(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("profile", "vm profile build", "vm profile build <suite/profile>"))
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	image, err := vmprofile.NewBuildService(c.Profiles, c.imageService(), c.Store.Dir()).Build(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

func (c *CLI) profileCatalogService() vmprofile.CatalogService {
	return vmprofile.NewCatalogService(c.Profiles, c.Store)
}
