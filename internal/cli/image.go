package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	vmimage "github.com/awrenn/vm/internal/image"
)

func (c *CLI) build(args []string, tag string) int {
	if tag == "" || len(args) != 1 {
		summary := "image tag is required"
		fields := []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "expected option", Value: "-t <tag>"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		if tag != "" {
			summary, fields = "build directory is required", []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Fields: fields})
	}
	if err := c.Store.CheckImageBuild(tag); err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sshIdentity, err := identity.Ensure(filepath.Join(c.Store.Dir(), "ssh"))
	if err != nil {
		return c.fail(err)
	}
	image, err := c.Builder.Build(ctx, args[0], map[string]string{
		"vm_ssh_authorized_key":   strings.TrimSpace(sshIdentity.PublicKey),
		"vm_ssh_private_key_file": sshIdentity.PrivateKeyPath,
	})
	if err != nil {
		return c.fail(err)
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	image.ID, image.Tag, image.CreatedAt = id, tag, time.Now().UTC()
	image, err = c.Store.PublishImage(image)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

func (c *CLI) imagesList(args []string, quiet bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm images list", args, "vm images list [-q]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	images, err := c.Store.ListImages()
	if err != nil {
		return c.fail(err)
	}
	if quiet {
		for _, image := range images {
			fmt.Fprintln(c.Stdout, image.Hash)
		}
		return 0
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "HASH\tNAME\tVERSION\tCREATED\tCURRENT")
	for _, image := range images {
		current := ""
		if image.Current {
			current = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", shortHash(image.Hash), image.Tag,
			image.Version, image.CreatedAt.UTC().Format(time.RFC3339), current)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) imagesDelete(args []string, force bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("image", "vm images delete", "vm images delete [--force] <name|hash> [name|hash...]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	service := c.imageService()
	for _, target := range args {
		images, err := service.Delete(context.Background(), vmimage.DeletionRequest{Target: target, Force: force})
		if err != nil {
			return c.fail(err)
		}
		for _, image := range images {
			fmt.Fprintln(c.Stdout, image.Hash)
		}
	}
	return 0
}

func (c *CLI) imagesPrune(args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm images prune", args, "vm images prune"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	images, err := c.imageService().Prune()
	if err != nil {
		return c.fail(err)
	}
	for _, image := range images {
		fmt.Fprintln(c.Stdout, image.Hash)
	}
	return 0
}

func (c *CLI) imageService() vmimage.ImageService {
	return vmimage.NewImageService(c.Store, c.machineService())
}
