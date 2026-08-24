// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/app"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	vmimage "github.com/awrenn/vm/internal/image"
	"github.com/awrenn/vm/internal/ociregistry"
)

func (c *CLI) buildImage(ctx context.Context, args []string, tag, parent string, rawArguments []string, commandName string) int {
	if tag == "" || len(args) != 1 {
		summary := "image tag is required"
		usage := commandName + " -t <tag> [--from <image>] [--arg <name=value>...] <directory>"
		fields := []diagnostic.Field{{Label: "command", Value: commandName}, {Label: "expected option", Value: "-t <tag>"}, {Label: "usage", Value: usage}}
		if tag != "" {
			summary, fields = "build directory is required", []diagnostic.Field{{Label: "command", Value: commandName}, {Label: "usage", Value: usage}}
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Fields: fields})
	}
	arguments, err := parseImageBuildArguments(rawArguments)
	if err != nil {
		return c.usageFail(err)
	}
	return c.buildImageWithArguments(ctx, tag, args[0], parent, arguments)
}

func (c *CLI) buildImageWithArguments(ctx context.Context, tag, directory, parent string, arguments map[string]string) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	service := c.imageApplicationService()
	if service.Build == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image build capability is unavailable"})
	}
	response, err := service.Build(ctx, app.BuildImageRequest{Tag: tag, Directory: directory, Parent: parent, Arguments: arguments})
	if err != nil {
		return c.fail(err)
	}
	c.printStdout(response.Image.Hash)
	return 0
}

func parseImageBuildArguments(raw []string) (map[string]string, error) {
	arguments := make(map[string]string, len(raw))
	for index, entry := range raw {
		name, value, found := strings.Cut(entry, "=")
		if !found || name == "" {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image build argument is invalid", Fields: []diagnostic.Field{{Label: "argument", Value: "entry " + strconv.Itoa(index+1)}}, Hint: "use '--arg NAME=VALUE'; an empty value is allowed"}
		}
		if _, exists := arguments[name]; exists {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image build argument is repeated", Fields: []diagnostic.Field{{Label: "argument", Value: name}}, Hint: "pass each image build argument once"}
		}
		arguments[name] = value
	}
	return arguments, nil
}

func (c *CLI) imagesList(ctx context.Context, args []string, quiet bool) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm images list", args, "vm images list [-q]"))
	}
	service := c.imageApplicationService()
	if service.List == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image list capability is unavailable"})
	}
	response, err := service.List(ctx, app.ListImagesRequest{})
	if err != nil {
		return c.fail(err)
	}
	images := response.Images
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

func (c *CLI) imageLayers(ctx context.Context, args []string) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("image", "vm image layers", "vm image layers <name|hash>"))
	}
	if len(args) != 1 {
		return c.usageFail(unexpectedArguments("vm image layers", args[1:], "vm image layers <name|hash>"))
	}
	service := c.imageApplicationService()
	if service.Layers == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image layers capability is unavailable"})
	}
	response, err := service.Layers(ctx, app.ImageTargetRequest{Target: args[0]})
	if err != nil {
		return c.fail(err)
	}
	for _, layer := range response.Images {
		c.printStdout(layer.Hash)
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
	service := c.imageApplicationService()
	if service.Delete == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image delete capability is unavailable"})
	}
	response, operationErr := service.Delete(ctx, app.DeleteImagesRequest{Targets: args, Force: force})
	for _, image := range response.Images {
		c.printStdout(image.Hash)
	}
	if operationErr != nil {
		return c.fail(operationErr)
	}
	return 0
}

func (c *CLI) imagesPrune(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm images prune", args, "vm images prune"))
	}
	service := c.imageApplicationService()
	if service.Prune == nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image prune capability is unavailable"})
	}
	response, err := service.Prune(ctx, app.PruneImagesRequest{})
	if err != nil {
		return c.fail(err)
	}
	for _, image := range response.Images {
		c.printStdout(image.Hash)
	}
	return 0
}

func (c *CLI) imageService() vmimage.ImageService {
	return vmimage.NewImageService(c.Store, c.machineService(), c.Builder)
}

func (c *CLI) imageApplicationService() app.ImageService {
	if c.useRuntimeFactory {
		return c.application.Images
	}
	resource := c.imageService()
	credentials := ociregistry.NewCredentialService()
	transfer := c.registryTransferService()
	var reconcile app.ReconcileRuntime
	if c.Reconciler != nil {
		reconcile = c.Reconciler.Reconcile
	}
	return app.NewImageService(app.ImageServiceConfig{
		BuildResolved: resource.Build, ListResolved: c.Store.ListImages,
		Resolve: c.Store.ResolveImage, ResolveChain: c.Store.ResolveImageChain,
		DeleteResolved: resource.Delete, PruneResolved: resource.Prune,
		ExportResolved: resource.Export, ImportResolved: resource.Import,
		LoginResolved: credentials.Login, LogoutResolved: credentials.Logout,
		PushResolved: transfer.Push, PullResolved: transfer.Pull,
		Emit:      c.emitApplicationEvent,
		Reconcile: reconcile,
	})
}
