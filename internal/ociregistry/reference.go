// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociregistry

import (
	"fmt"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/nvidia-dev/vmctl/internal/registryhost"
)

const defaultImageTag = "latest"

func ParseReference(raw string, push bool) (name.Reference, error) {
	return parseReference(raw, push, "")
}

func ParseReferenceWithDefaultRegistry(raw string, push bool, defaultRegistry string) (name.Reference, error) {
	return parseReference(raw, push, defaultRegistry)
}

func parseReference(raw string, push bool, defaultRegistry string) (name.Reference, error) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return nil, fmt.Errorf("registry reference is empty or contains whitespace")
	}
	host := ""
	slash := strings.IndexByte(raw, '/')
	if slash >= 1 {
		candidate := raw[:slash]
		explicit, err := registryhost.Explicit(candidate)
		if err != nil {
			return nil, err
		}
		if explicit {
			host = candidate
		}
	}
	if host == "" {
		if defaultRegistry == "" {
			return nil, fmt.Errorf("registry reference must include an explicit registry host")
		}
		registry, err := registryhost.Parse(defaultRegistry)
		if err != nil {
			return nil, fmt.Errorf("default registry is invalid: %w", err)
		}
		host = registry.Name()
		raw = host + "/" + raw
	}
	last := raw[strings.LastIndexByte(raw, '/')+1:]
	hasDigest := strings.Contains(last, "@") || strings.Contains(raw, "@")
	hasTag := strings.LastIndexByte(last, ':') > strings.LastIndexByte(last, ']')
	if push && hasDigest {
		return nil, fmt.Errorf("push reference must use a tag, not a digest")
	}
	if !hasTag && !hasDigest {
		raw += ":" + defaultImageTag
	}
	options := []name.Option{name.StrictValidation}
	loopback, err := registryhost.Loopback(host)
	if err != nil {
		return nil, err
	}
	if loopback {
		options = append(options, name.Insecure)
	}
	reference, err := name.ParseReference(raw, options...)
	if err != nil {
		return nil, fmt.Errorf("parse registry reference: %w", err)
	}
	return reference, nil
}

func ParseRegistry(raw string) (name.Registry, error) {
	return registryhost.Parse(raw)
}

func LocalName(reference name.Reference) string {
	repository := reference.Context().RepositoryStr()
	if index := strings.LastIndexByte(repository, '/'); index >= 0 {
		return repository[index+1:]
	}
	return repository
}
