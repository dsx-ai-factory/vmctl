package cli

import (
	"context"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	vmimage "github.com/awrenn/vm/internal/image"
)

func (c *CLI) build(ctx context.Context, args []string, tag string) int {
	if tag == "" || len(args) != 1 {
		summary := "image tag is required"
		fields := []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "expected option", Value: "-t <tag>"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		if tag != "" {
			summary, fields = "build directory is required", []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Fields: fields})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	image, err := c.imageService().Build(ctx, vmimage.BuildRequest{Tag: tag, Directory: args[0]})
	if err != nil {
		return c.fail(err)
	}
	_, _ = fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

func (c *CLI) imagesList(ctx context.Context, args []string, quiet bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm images list", args, "vm images list [-q]"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	images, err := c.Store.ListImages(ctx)
	if err != nil {
		return c.fail(err)
	}
	if quiet {
		for _, image := range images {
			_, _ = fmt.Fprintln(c.Stdout, image.Hash)
		}
		return 0
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "HASH\tNAME\tVERSION\tCREATED\tCURRENT")
	for _, image := range images {
		current := ""
		if image.Current {
			current = "yes"
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", shortHash(image.Hash), image.Tag,
			image.Version, image.CreatedAt.UTC().Format(time.RFC3339), current)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) imagesDelete(ctx context.Context, args []string, force bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("image", "vm images delete", "vm images delete [--force] <name|hash> [name|hash...]"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	service := c.imageService()
	for _, target := range args {
		images, err := service.Delete(ctx, vmimage.DeletionRequest{Target: target, Force: force})
		if err != nil {
			return c.fail(err)
		}
		for _, image := range images {
			_, _ = fmt.Fprintln(c.Stdout, image.Hash)
		}
	}
	return 0
}

func (c *CLI) imagesPrune(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm images prune", args, "vm images prune"))
	}
	if err := c.reconcileRuntimeState(ctx); err != nil {
		return c.fail(err)
	}
	images, err := c.imageService().Prune(ctx)
	if err != nil {
		return c.fail(err)
	}
	for _, image := range images {
		_, _ = fmt.Fprintln(c.Stdout, image.Hash)
	}
	return 0
}

func (c *CLI) imageService() vmimage.ImageService {
	return vmimage.NewImageService(c.Store, c.machineService(), c.Builder)
}
