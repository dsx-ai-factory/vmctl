package cli

import (
	"context"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	vmimage "github.com/awrenn/vm/internal/image"
)

func (c *CLI) build(ctx context.Context, args []string, tag, parent string) int {
	if tag == "" || len(args) != 1 {
		summary := "image tag is required"
		fields := []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "expected option", Value: "-t <tag>"}, {Label: "usage", Value: "vm build -t <tag> [--from <image>] <directory>"}}
		if tag != "" {
			summary, fields = "build directory is required", []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "usage", Value: "vm build -t <tag> [--from <image>] <directory>"}}
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Fields: fields})
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	image, err := c.imageService().Build(ctx, vmimage.BuildRequest{Tag: tag, Directory: args[0], Parent: parent})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(image.Hash)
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
			c.printStdout(image.Hash)
		}
		return 0
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	c.printTable(w, "HASH\tNAME\tVERSION\tSIZE\tCREATED\tCURRENT")
	for _, image := range images {
		current := ""
		if image.Current {
			current = "yes"
		}
		c.printTablef(w, "%s\t%s\t%d\t%s\t%s\t%s\n", shortHash(image.Hash), image.Tag,
			image.Version, formatImageSize(image), image.CreatedAt.UTC().Format(time.RFC3339), current)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func formatImageSize(image domain.Image) string {
	if !image.Managed {
		return "-"
	}
	return formatIECBytes(image.SizeBytes)
}

func formatIECBytes(size int64) string {
	const base = int64(1024)
	if size < base {
		return strconv.FormatInt(size, 10) + " B"
	}
	units := [...]string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"}
	value := float64(size)
	for index, unit := range units {
		value /= float64(base)
		if value < float64(base) || index == len(units)-1 {
			formatted := strconv.FormatFloat(value, 'f', 1, 64)
			return strings.TrimSuffix(formatted, ".0") + " " + unit
		}
	}
	return ""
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
			c.printStdout(image.Hash)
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
		c.printStdout(image.Hash)
	}
	return 0
}

func (c *CLI) imageService() vmimage.ImageService {
	return vmimage.NewImageService(c.Store, c.machineService(), c.Builder)
}
