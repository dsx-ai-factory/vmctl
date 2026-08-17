package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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

func (c *CLI) build(args []string) int {
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	tag := flags.String("t", "", "image tag")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm build", err))
	}
	if *tag == "" || flags.NArg() != 1 {
		summary := "image tag is required"
		fields := []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "expected option", Value: "-t <tag>"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		if *tag != "" {
			summary, fields = "build directory is required", []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Fields: fields})
	}
	if err := c.Store.CheckImageBuild(*tag); err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sshIdentity, err := identity.Ensure(filepath.Join(c.Store.Dir(), "ssh"))
	if err != nil {
		return c.fail(err)
	}
	image, err := c.Builder.Build(ctx, flags.Arg(0), map[string]string{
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
	image.ID, image.Tag, image.CreatedAt = id, *tag, time.Now().UTC()
	image, err = c.Store.PublishImage(image)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

func (c *CLI) images(args []string) int {
	if len(args) == 0 {
		return c.imagesList(nil)
	}
	if strings.HasPrefix(args[0], "-") {
		return c.imagesList(args)
	}
	switch args[0] {
	case "list", "ls":
		return c.imagesList(args[1:])
	case "delete", "rm":
		return c.imagesDelete(args[1:])
	case "export":
		return c.imageExport(args[1:])
	case "import":
		return c.imageImport(args[1:])
	case "login":
		return c.imageLogin(args[1:])
	case "logout":
		return c.imageLogout(args[1:])
	case "push":
		return c.imagePush(args[1:])
	case "pull":
		return c.imagePull(args[1:])
	case "prune":
		return c.imagesPrune(args[1:])
	default:
		return c.usageFail(unknownSubcommand("image", args[0], "delete, export, import, list, login, logout, ls, pull, push, prune, or rm"))
	}
}

func (c *CLI) imagesList(args []string) int {
	flags := flag.NewFlagSet("images list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print only image IDs")
	flags.BoolVar(&quiet, "quiet", false, "print only image IDs")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm images list", err))
	}
	if flags.NArg() != 0 {
		return c.usageFail(unexpectedArguments("vm images list", flags.Args(), "vm images list [-q]"))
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

func (c *CLI) imagesDelete(args []string) int {
	flags := flag.NewFlagSet("images delete", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	force := flags.Bool("f", false, "destroy dependent machines and their storage")
	flags.BoolVar(force, "force", false, "destroy dependent machines and their storage")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm images delete", err))
	}
	if flags.NArg() == 0 {
		return c.usageFail(requiredInput("image", "vm images delete", "vm images delete [--force] <name|hash> [name|hash...]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	for _, target := range flags.Args() {
		images, err := c.Store.RemoveImage(target)
		if *force && errors.Is(err, state.ErrImageInUse) {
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
