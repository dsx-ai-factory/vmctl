// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociregistry

import (
	"fmt"
	"net"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
)

func ParseReference(raw string, push bool) (name.Reference, error) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return nil, fmt.Errorf("registry reference is empty or contains whitespace")
	}
	slash := strings.IndexByte(raw, '/')
	if slash < 1 {
		return nil, fmt.Errorf("registry reference must include an explicit registry host")
	}
	host := raw[:slash]
	explicit, err := explicitRegistryHost(host)
	if err != nil {
		return nil, err
	}
	if !explicit {
		return nil, fmt.Errorf("registry reference must include an explicit registry host")
	}
	last := raw[strings.LastIndexByte(raw, '/')+1:]
	hasDigest := strings.Contains(last, "@") || strings.Contains(raw, "@")
	hasTag := strings.LastIndexByte(last, ':') > strings.LastIndexByte(last, ']')
	if push && (!hasTag || hasDigest) {
		return nil, fmt.Errorf("push reference must end in an explicit tag")
	}
	if !push && !hasTag && !hasDigest {
		return nil, fmt.Errorf("pull reference must end in an explicit tag or digest")
	}
	options := []name.Option{name.StrictValidation}
	loopback, err := loopbackRegistry(host)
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
	if raw == "" || strings.ContainsAny(raw, "/ \t\r\n") {
		return name.Registry{}, fmt.Errorf("registry host is invalid")
	}
	explicit, err := explicitRegistryHost(raw)
	if err != nil {
		return name.Registry{}, err
	}
	if !explicit {
		return name.Registry{}, fmt.Errorf("registry host is invalid")
	}
	options := []name.Option{name.StrictValidation}
	loopback, err := loopbackRegistry(raw)
	if err != nil {
		return name.Registry{}, err
	}
	if loopback {
		options = append(options, name.Insecure)
	}
	registry, err := name.NewRegistry(raw, options...)
	if err != nil {
		return name.Registry{}, fmt.Errorf("parse registry host: %w", err)
	}
	return registry, nil
}

func LocalName(reference name.Reference) string {
	repository := reference.Context().RepositoryStr()
	if index := strings.LastIndexByte(repository, '/'); index >= 0 {
		return repository[index+1:]
	}
	return repository
}

func explicitRegistryHost(host string) (bool, error) {
	name, err := registryHostname(host)
	if err != nil {
		return false, err
	}
	return name == "localhost" || net.ParseIP(name) != nil || strings.Contains(name, "."), nil
}

func loopbackRegistry(host string) (bool, error) {
	name, err := registryHostname(host)
	if err != nil {
		return false, err
	}
	if name == "localhost" {
		return true, nil
	}
	ip := net.ParseIP(name)
	return ip != nil && ip.IsLoopback(), nil
}

func registryHostname(host string) (string, error) {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		name := host[1 : len(host)-1]
		if net.ParseIP(name) != nil {
			return name, nil
		}
	}
	if net.ParseIP(host) != nil || !strings.ContainsRune(host, ':') {
		return host, nil
	}
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		return "", fmt.Errorf("parse registry host %q: %w", host, err)
	}
	return strings.Trim(name, "[]"), nil
}
