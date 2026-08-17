package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/imageartifact"
)

func (c *CLI) imageExport(args []string) int {
	target, output, err := parseImageExportArgs(args)
	if err != nil {
		return c.usageFail(err)
	}
	image, err := c.Store.ResolveImage(target)
	if err != nil {
		return c.fail(err)
	}
	if err := c.Store.VerifyImage(image); err != nil {
		return c.fail(err)
	}
	if output == "-" {
		if err := imageartifact.Write(c.Stdout, image); err != nil {
			return c.fail(imageExportError(target, "standard output", err))
		}
		return 0
	}
	if err := writeImageArtifactFile(output, func(writer io.Writer) error {
		return imageartifact.Write(writer, image)
	}); err != nil {
		return c.fail(imageExportError(target, output, err))
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

func (c *CLI) imageImport(args []string) int {
	sourcePath, tag, replace, err := parseImageImportArgs(args)
	if err != nil {
		return c.usageFail(err)
	}
	var source io.Reader = c.Stdin
	var sourceFile *os.File
	if sourcePath != "-" {
		sourceFile, err = os.Open(sourcePath)
		if err != nil {
			code := diagnostic.CodeUnavailable
			summary := "image artifact cannot be opened"
			hint := "verify the artifact path and its permissions"
			if errors.Is(err, os.ErrNotExist) {
				code, summary = diagnostic.CodeNotFound, "image artifact was not found"
				hint = "correct the artifact path or use '-' to read from standard input"
			} else if errors.Is(err, os.ErrPermission) {
				code, summary = diagnostic.CodePermission, "image artifact cannot be read"
			}
			return c.fail(&diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: sourcePath}}, Hint: hint, Cause: err})
		}
		defer sourceFile.Close()
		info, statErr := sourceFile.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image artifact must be a regular file", Fields: []diagnostic.Field{{Label: "expected path", Value: sourcePath}}, Cause: statErr})
		}
		source = sourceFile
	}
	published, err := c.publishImageArtifact(source, sourcePath, tag, replace, "", "")
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, published.Hash)
	return 0
}

func (c *CLI) publishImageArtifact(source io.Reader, sourceLabel, tag string, replace bool, expectedHash, expectedArch string) (domain.Image, error) {
	if _, err := c.Store.ListImages(); err != nil {
		return domain.Image{}, err
	}
	imageDirectory := filepath.Join(c.Store.Dir(), "images")
	if err := os.MkdirAll(imageDirectory, 0o700); err != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image import storage cannot be created", Fields: []diagnostic.Field{{Label: "expected path", Value: imageDirectory}}, Cause: err}
	}
	temporary, err := os.MkdirTemp(imageDirectory, ".import-")
	if err != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary image import storage cannot be created", Fields: []diagnostic.Field{{Label: "expected path", Value: imageDirectory}}, Cause: err}
	}
	defer os.RemoveAll(temporary)
	image, provenance, err := imageartifact.Read(source, filepath.Join(temporary, "disk.import"))
	if err != nil {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image artifact is invalid", Fields: []diagnostic.Field{{Label: "source", Value: sourceLabel}, {Label: "problem", Value: err.Error()}}, Hint: "obtain a complete artifact exported by a compatible vm version", Cause: err}
	}
	if expectedHash != "" && image.Hash != expectedHash {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "remote image metadata does not match its artifact", Fields: []diagnostic.Field{{Label: "source", Value: sourceLabel}, {Label: "config hash", Value: expectedHash}, {Label: "artifact hash", Value: image.Hash}}}
	}
	if expectedArch != "" && image.Arch != expectedArch {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "remote image architecture does not match its artifact", Fields: []diagnostic.Field{{Label: "source", Value: sourceLabel}, {Label: "config architecture", Value: expectedArch}, {Label: "artifact architecture", Value: image.Arch}}}
	}
	if tag == "" {
		tag = provenance.Name
	}
	id, err := identifier.New()
	if err != nil {
		return domain.Image{}, err
	}
	image.ID, image.Tag, image.CreatedAt = id, tag, time.Now().UTC()
	published, err := c.Store.PublishImportedImage(image, replace)
	if err != nil {
		var structured *diagnostic.Error
		if errors.As(err, &structured) {
			return domain.Image{}, err
		}
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image artifact could not be published", Fields: []diagnostic.Field{{Label: "source", Value: sourceLabel}, {Label: "image", Value: tag}}, Cause: err}
	}
	return published, nil
}

func parseImageExportArgs(args []string) (string, string, error) {
	var target, output string
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--output":
			index++
			if index >= len(args) || args[index] == "" {
				return "", "", requiredInput("output path", "vm image export", "vm image export <name|hash> --output <path|->")
			}
			output = args[index]
		case strings.HasPrefix(argument, "--output="):
			output = strings.TrimPrefix(argument, "--output=")
		case strings.HasPrefix(argument, "-"):
			return "", "", imageTransferOptionError("vm image export", argument)
		case target == "":
			target = argument
		default:
			return "", "", unexpectedArguments("vm image export", []string{argument}, "vm image export <name|hash> --output <path|->")
		}
	}
	if target == "" {
		return "", "", requiredInput("image", "vm image export", "vm image export <name|hash> --output <path|->")
	}
	if output == "" {
		return "", "", requiredInput("output path", "vm image export", "vm image export <name|hash> --output <path|->")
	}
	return target, output, nil
}

func parseImageImportArgs(args []string) (string, string, bool, error) {
	var source, tag string
	var replace bool
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--tag":
			index++
			if index >= len(args) || args[index] == "" {
				return "", "", false, requiredInput("image name", "vm image import", "vm image import <path|-> [--tag <name>] [--replace]")
			}
			tag = args[index]
		case strings.HasPrefix(argument, "--tag="):
			tag = strings.TrimPrefix(argument, "--tag=")
		case argument == "--replace":
			replace = true
		case strings.HasPrefix(argument, "-") && argument != "-":
			return "", "", false, imageTransferOptionError("vm image import", argument)
		case source == "":
			source = argument
		default:
			return "", "", false, unexpectedArguments("vm image import", []string{argument}, "vm image import <path|-> [--tag <name>] [--replace]")
		}
	}
	if source == "" {
		return "", "", false, requiredInput("image artifact", "vm image import", "vm image import <path|-> [--tag <name>] [--replace]")
	}
	return source, tag, replace, nil
}

func writeImageArtifactFile(path string, write func(io.Writer) error) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".vm-image-export-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return err
	}
	writeErr := write(temporary)
	if writeErr == nil {
		writeErr = temporary.Sync()
	}
	if closeErr := temporary.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return writeErr
	}
	if err := os.Link(temporaryPath, path); err != nil {
		return err
	}
	if err := os.Remove(temporaryPath); err != nil {
		_ = os.Remove(path)
		return err
	}
	directoryFile, err := os.Open(directory)
	if err != nil {
		return err
	}
	syncErr := directoryFile.Sync()
	closeErr := directoryFile.Close()
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}

func imageExportError(target, destination string, cause error) error {
	code := diagnostic.CodeUnavailable
	summary := "image artifact could not be exported"
	hint := "verify the destination directory and available space"
	if errors.Is(cause, os.ErrExist) {
		code, summary = diagnostic.CodeConflict, "image artifact destination already exists"
		hint = "choose a different destination or remove the existing file"
	} else if errors.Is(cause, os.ErrPermission) {
		code, summary = diagnostic.CodePermission, "image artifact destination is not writable"
		hint = "choose a writable destination or correct its permissions"
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "image", Value: target}, {Label: "destination", Value: destination}}, Hint: hint, Cause: cause}
}

func imageTransferOptionError(command, option string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "unknown option", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "option", Value: option}}}
}
