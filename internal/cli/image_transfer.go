package cli

import (
	"context"
	"fmt"

	vmimage "github.com/awrenn/vm/internal/image"
)

func (c *CLI) imageExport(ctx context.Context, args []string, output string) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("image", "vm image export", "vm image export <name|hash> --output <path|->"))
	}
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm image export", []string{args[1]}, "vm image export <name|hash> --output <path|->"))
	}
	if output == "" {
		return c.usageFail(requiredInput("output path", "vm image export", "vm image export <name|hash> --output <path|->"))
	}
	result, err := c.imageService().Export(ctx, vmimage.ExportRequest{
		Target: args[0], Destination: output, Output: c.Stdout,
	})
	if err != nil {
		return c.fail(err)
	}
	if !result.Streamed {
		_, _ = fmt.Fprintln(c.Stdout, result.Image.Hash)
	}
	return 0
}

func (c *CLI) imageImport(ctx context.Context, args []string, tag string, replace bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("image artifact", "vm image import", "vm image import <path|-> [--tag <name>] [--replace]"))
	}
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm image import", []string{args[1]}, "vm image import <path|-> [--tag <name>] [--replace]"))
	}
	published, err := c.imageService().Import(ctx, vmimage.ImportRequest{
		SourcePath: args[0], Input: c.Stdin, Tag: tag, Replace: replace,
	})
	if err != nil {
		return c.fail(err)
	}
	_, _ = fmt.Fprintln(c.Stdout, published.Hash)
	return 0
}
