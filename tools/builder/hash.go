// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const imageInputHashDomain = "vm-library-image-v2"

func calculateInputHashes(libraryDirectory string, nodes []Node, byName map[string]int) error {
	states := make(map[string]uint8, len(nodes))
	var calculate func(string) error
	calculate = func(name string) error {
		index := byName[name]
		switch states[name] {
		case 2:
			return nil
		case 1:
			return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "library image input graph contains an unexpected cycle", Fields: []diagnostic.Field{{Label: "image", Value: name}}}
		}
		states[name] = 1
		node := &nodes[index]
		inputs, err := imageFileInputs(libraryDirectory, *node)
		if err != nil {
			return err
		}
		if node.Parent != "" {
			if err := calculate(node.Parent); err != nil {
				return err
			}
			inputs = append(inputs, Input{Kind: "parent", Path: node.Parent, Hash: nodes[byName[node.Parent]].InputHash})
		}
		node.Inputs = inputs
		node.InputHash = hashInputs(node.Name, inputs)
		states[name] = 2
		return nil
	}
	for _, node := range nodes {
		if err := calculate(node.Name); err != nil {
			return err
		}
	}
	return nil
}

func imageFileInputs(libraryDirectory string, node Node) ([]Input, error) {
	files := map[string]string{}
	buildDirectory := filepath.Join(libraryDirectory, filepath.FromSlash(node.BuildDirectory))
	if err := collectInputFiles(libraryDirectory, filepath.Dir(buildDirectory), true, files); err != nil {
		return nil, imageInputFailure(node.Name, err)
	}
	for _, relative := range node.InputPaths {
		path := filepath.Join(libraryDirectory, filepath.FromSlash(relative))
		if err := collectInputFiles(libraryDirectory, path, false, files); err != nil {
			return nil, imageInputFailure(node.Name, err)
		}
	}
	repositoryFiles := map[string]string{}
	repositoryDirectory := filepath.Dir(filepath.Clean(libraryDirectory))
	for _, relative := range node.RepositoryInputPaths {
		path := filepath.Join(repositoryDirectory, filepath.FromSlash(relative))
		if err := collectInputFiles(repositoryDirectory, path, false, repositoryFiles); err != nil {
			return nil, imageInputFailure(node.Name, err)
		}
	}
	inputs, err := hashedFileInputs(node.Name, files, "file")
	if err != nil {
		return nil, err
	}
	repositoryInputs, err := hashedFileInputs(node.Name, repositoryFiles, "repository-file")
	if err != nil {
		return nil, err
	}
	return append(inputs, repositoryInputs...), nil
}

func hashedFileInputs(image string, files map[string]string, kind string) ([]Input, error) {
	paths := make([]string, 0, len(files))
	for relative := range files {
		paths = append(paths, relative)
	}
	sort.Strings(paths)
	inputs := make([]Input, 0, len(paths))
	for _, relative := range paths {
		path := files[relative]
		info, err := os.Lstat(path)
		if err != nil {
			return nil, imageInputFailure(image, err)
		}
		if !info.Mode().IsRegular() {
			return nil, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "library image input is not a regular file",
				Fields: []diagnostic.Field{{Label: "image", Value: image}, {Label: "expected path", Value: path}},
				Hint:   "replace the input with a regular repository-owned file",
			}
		}
		digest, err := inputFileHash(path)
		if err != nil {
			return nil, imageInputFailure(image, err)
		}
		inputs = append(inputs, Input{Kind: kind, Path: filepath.ToSlash(relative), Mode: fmt.Sprintf("%04o", info.Mode().Perm()), Hash: digest})
	}
	return inputs, nil
}

func collectInputFiles(libraryDirectory, requested string, excludeGenerated bool, files map[string]string) error {
	info, err := os.Lstat(requested)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "library image inputs do not permit symbolic links", Fields: []diagnostic.Field{{Label: "received path", Value: requested}}, Hint: "replace the symbolic link with repository-owned files"}
	}
	if info.Mode().IsRegular() {
		relative, err := filepath.Rel(libraryDirectory, requested)
		if err != nil {
			return err
		}
		if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "library image input is outside the library directory", Fields: []diagnostic.Field{{Label: "received path", Value: requested}}, Hint: "select a repository-owned path beneath the library directory"}
		}
		files[filepath.ToSlash(relative)] = requested
		return nil
	}
	if !info.IsDir() {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "library image input has an unsupported file type", Fields: []diagnostic.Field{{Label: "received path", Value: requested}}, Hint: "use regular files and directories only"}
	}
	return filepath.WalkDir(requested, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == requested {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "library image inputs do not permit symbolic links", Fields: []diagnostic.Field{{Label: "received path", Value: path}}, Hint: "replace the symbolic link with repository-owned files"}
		}
		if entry.IsDir() {
			if excludeGenerated && (entry.Name() == "tests" || entry.Name() == "output") {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "library image input has an unsupported file type", Fields: []diagnostic.Field{{Label: "received path", Value: path}}, Hint: "use regular files and directories only"}
		}
		return collectInputFiles(libraryDirectory, path, false, files)
	})
}

func inputFileHash(path string) (_ string, returnErr error) {
	file, err := os.Open(path) // #nosec G304 -- path is a planner-validated repository input
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, closeErr)
		}
	}()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil)), nil
}

func hashInputs(image string, inputs []Input) string {
	payload := make([]byte, 0, 256+len(inputs)*128)
	payload = appendField(payload, imageInputHashDomain, image)
	for _, input := range inputs {
		payload = appendField(payload, input.Kind, input.Path, input.Mode, input.Hash)
	}
	digest := sha256.Sum256(payload)
	return hex.EncodeToString(digest[:])
}

func appendField(destination []byte, values ...string) []byte {
	for _, value := range values {
		destination = append(destination, value...)
		destination = append(destination, 0)
	}
	return destination
}

func imageInputFailure(image string, cause error) error {
	var structured *diagnostic.Error
	if errors.As(cause, &structured) {
		if len(structured.Fields) == 0 || structured.Fields[0].Label != "image" {
			structured.Fields = append([]diagnostic.Field{{Label: "image", Value: image}}, structured.Fields...)
		}
		return structured
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "library image inputs cannot be hashed", Fields: []diagnostic.Field{{Label: "image", Value: image}}, Cause: cause}
}
