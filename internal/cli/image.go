package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/state"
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
	for _, target := range args {
		images, err := c.Store.RemoveImage(target)
		if force && errors.Is(err, state.ErrImageInUse) {
			var inUse *state.ImageInUseError
			if !errors.As(err, &inUse) {
				return c.fail(err)
			}
			if err := c.destroyImageMachines(inUse.Machines); err != nil {
				return c.fail(err)
			}
			images, err = c.Store.RemoveImage(target)
		}
		if err != nil {
			return c.fail(err)
		}
		if err := c.removeImageArtifacts(images, false); err != nil {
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
	images, err := c.Store.PruneImages()
	if err != nil {
		return c.fail(err)
	}
	if err := c.removeImageArtifacts(images, true); err != nil {
		return c.fail(err)
	}
	for _, image := range images {
		fmt.Fprintln(c.Stdout, image.Hash)
	}
	return 0
}

func (c *CLI) removeImageArtifacts(images []domain.Image, pruned bool) error {
	remaining, err := c.Store.ListImages()
	if err != nil {
		return err
	}
	retainedPaths := make(map[string]struct{}, len(remaining))
	for _, image := range remaining {
		if image.DiskPath != "" {
			retainedPaths[image.DiskPath] = struct{}{}
		}
	}
	removedPaths := make(map[string]struct{}, len(images))
	for _, image := range images {
		path := image.DiskPath
		if path == "" {
			continue
		}
		if _, retained := retainedPaths[path]; retained {
			continue
		}
		if _, removed := removedPaths[path]; removed {
			continue
		}
		if image.Managed {
			expected := filepath.Join(c.Store.Dir(), "images", strings.TrimPrefix(image.Hash, "sha256:"))
			if filepath.Clean(filepath.Dir(path)) != filepath.Clean(expected) || !strings.HasPrefix(filepath.Base(path), "disk.") {
				return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "managed image artifact failed deletion safety validation", Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "hash", Value: image.Hash}, {Label: "recorded path", Value: path}, {Label: "expected directory", Value: expected}}, Hint: "inspect the state database and image storage; no artifact was removed"}
			}
			if err := os.RemoveAll(expected); err != nil {
				return deletedImageArtifactError(image, expected, pruned, err)
			}
		} else if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return deletedImageArtifactError(image, path, pruned, err)
		}
		removedPaths[path] = struct{}{}
	}
	return nil
}

func deletedImageArtifactError(image domain.Image, path string, pruned bool, cause error) error {
	summary := "image was deleted but its artifact could not be removed"
	if pruned {
		summary = "image version was pruned but its artifact could not be removed"
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "version", Value: strconv.FormatInt(image.Version, 10)}, {Label: "hash", Value: image.Hash}, {Label: "orphaned path", Value: path}}, Hint: "inspect and remove the orphaned directory manually", Cause: cause}
}
