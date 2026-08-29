// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	builderclient "github.com/nvidia-dev/vmctl/internal/clients/librarybuilder"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const defaultMaximumLayer = 6

type commandRunner interface {
	Run(context.Context, string, string, ...string) error
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, builderclient.NewLive(os.Stdout, os.Stderr)); err != nil {
		if _, writeErr := fmt.Fprintf(os.Stderr, "library-builder: %s\n", err); writeErr != nil {
			os.Exit(1)
		}
		os.Exit(2)
	}
}

func run(ctx context.Context, arguments []string, output io.Writer, runner commandRunner) error {
	flags := flag.NewFlagSet("library-builder", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	libraryDirectory := flags.String("library-dir", "library", "library root")
	maximumLayer := flags.Int("max-layer", defaultMaximumLayer, "maximum accepted layer")
	if err := flags.Parse(arguments); err != nil {
		return usageError(err)
	}
	if *maximumLayer < 0 {
		return usageError(errors.New("max-layer cannot be negative"))
	}
	args := flags.Args()
	if len(args) == 0 {
		return usageError(errors.New("command is required"))
	}
	plan, err := BuildPlan(*libraryDirectory, *maximumLayer)
	if err != nil {
		return err
	}
	switch args[0] {
	case "plan":
		if len(args) != 1 {
			return usageError(errors.New("plan accepts no arguments"))
		}
		encoder := json.NewEncoder(output)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(plan); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "library build plan could not be written", Cause: err}
		}
		return nil
	case "images":
		if len(args) != 1 {
			return usageError(errors.New("images accepts no arguments"))
		}
		for _, name := range plan.Names() {
			if _, err := fmt.Fprintln(output, name); err != nil {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "library image name could not be written", Cause: err}
			}
		}
		return nil
	case "names":
		if len(args) != 1 {
			return usageError(errors.New("names accepts no arguments"))
		}
		for _, name := range plan.Names() {
			if _, err := fmt.Fprintln(output, strings.TrimPrefix(name, "library/")); err != nil {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "library image name could not be written", Cause: err}
			}
		}
		return nil
	case "node":
		if len(args) != 3 {
			return usageError(errors.New("node requires an image name and field"))
		}
		node, found := plan.Node(args[1])
		if !found {
			return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "library image is not present in the build plan", Fields: []diagnostic.Field{{Label: "requested image", Value: args[1]}, {Label: "available images", Lines: plan.Names()}}, Hint: "select an image discovered beneath a library build directory"}
		}
		var value string
		switch args[2] {
		case "name":
			value = node.Name
		case "build-directory":
			value = node.BuildDirectory
		case "parent":
			value = node.Parent
		case "layer":
			value = strconv.Itoa(node.Layer)
		default:
			return usageError(fmt.Errorf("unknown node field %q", args[2]))
		}
		if value == "" {
			return nil
		}
		if _, err := fmt.Fprintln(output, value); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "library node field could not be written", Cause: err}
		}
		return nil
	case "matrix":
		if len(args) != 2 {
			return usageError(errors.New("matrix requires a layer number"))
		}
		layer, err := strconv.Atoi(args[1])
		if err != nil || layer < 0 || layer > *maximumLayer {
			return usageError(fmt.Errorf("invalid layer %q", args[1]))
		}
		return writeMatrix(output, plan, layer)
	case "build":
		return runBuild(ctx, args[1:], *libraryDirectory, plan, output, runner)
	default:
		return usageError(fmt.Errorf("unknown command %q", args[0]))
	}
}

func runBuild(ctx context.Context, arguments []string, libraryDirectory string, plan Plan, output io.Writer, runner commandRunner) error {
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	vmBinary := flags.String("vm", "build/bin/vm", "repository-built vm executable")
	stateDirectory := flags.String("state-dir", ".state", "vm state directory")
	if err := flags.Parse(arguments); err != nil {
		return usageError(err)
	}
	args := flags.Args()
	if len(args) != 1 {
		return usageError(errors.New("build requires one image name"))
	}
	node, found := plan.Node(args[0])
	if !found {
		return &diagnostic.Error{
			Code: diagnostic.CodeNotFound, Summary: "library image is not present in the build plan",
			Fields: []diagnostic.Field{{Label: "requested image", Value: args[0]}, {Label: "available images", Lines: plan.Names()}},
			Hint:   "select an image discovered beneath a library build directory",
		}
	}
	absLibrary, err := filepath.Abs(libraryDirectory)
	if err != nil {
		return filesystemFailure("library directory cannot be resolved", libraryDirectory, err)
	}
	buildDirectory := filepath.Join(absLibrary, filepath.FromSlash(node.BuildDirectory))
	ownerDirectory := filepath.Dir(buildDirectory)
	buildInputs := filepath.Join(ownerDirectory, "build-inputs.sh")
	if info, statErr := os.Stat(buildInputs); statErr == nil {
		if !info.Mode().IsRegular() {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "library image build-input hook is not a regular file", Fields: []diagnostic.Field{{Label: "expected path", Value: buildInputs}}, Hint: "replace the hook with a regular executable file"}
		}
		if err := runner.Run(ctx, "library image build inputs could not be prepared", buildInputs); err != nil {
			return err
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return filesystemFailure("library image build-input hook cannot be inspected", buildInputs, statErr)
	}
	if err := runner.Run(ctx, "library image build failed", *vmBinary, "--state-dir", *stateDirectory, "image", "build", "-t", node.Name, buildDirectory); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(output, node.Name); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "built library image name could not be written", Cause: err}
	}
	return nil
}

func writeMatrix(output io.Writer, plan Plan, requestedLayer int) error {
	type matrixNode struct {
		Image          string `json:"image"`
		Slug           string `json:"slug"`
		BuildDirectory string `json:"build_dir"`
		ParentImage    string `json:"parent_image,omitempty"`
		ParentSlug     string `json:"parent_slug,omitempty"`
	}
	type matrix struct {
		Include []matrixNode `json:"include"`
	}
	result := matrix{Include: []matrixNode{}}
	for _, node := range plan.Nodes {
		if node.Layer != requestedLayer {
			continue
		}
		entry := matrixNode{Image: strings.TrimPrefix(node.Name, "library/"), Slug: slug(node.Name), BuildDirectory: filepath.ToSlash(filepath.Join("library", node.BuildDirectory))}
		if node.Parent != "" {
			entry.ParentImage = strings.TrimPrefix(node.Parent, "library/")
			entry.ParentSlug = slug(node.Parent)
		}
		result.Include = append(result.Include, entry)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "library build matrix could not be encoded", Cause: err}
	}
	if _, err := fmt.Fprintln(output, string(encoded)); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "library build matrix could not be written", Cause: err}
	}
	return nil
}

func slug(name string) string {
	return strings.ReplaceAll(strings.TrimPrefix(name, "library/"), "/", "--")
}

func usageError(cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "library builder command is invalid",
		Fields: []diagnostic.Field{{Label: "usage", Value: "library-builder [--library-dir <path>] [--max-layer <number>] plan|images|names|node <image> <field>|matrix <layer>|build [options] <image>"}},
		Hint:   "correct the command arguments and retry", Cause: cause,
	}
}

func filesystemFailure(summary, path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
}
