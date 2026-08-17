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
	if !explicitRegistryHost(host) {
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
	if loopbackRegistry(host) {
		options = append(options, name.Insecure)
	}
	reference, err := name.ParseReference(raw, options...)
	if err != nil {
		return nil, fmt.Errorf("parse registry reference: %w", err)
	}
	return reference, nil
}

func ParseRegistry(raw string) (name.Registry, error) {
	if raw == "" || strings.ContainsAny(raw, "/ \t\r\n") || !explicitRegistryHost(raw) {
		return name.Registry{}, fmt.Errorf("registry host is invalid")
	}
	options := []name.Option{name.StrictValidation}
	if loopbackRegistry(raw) {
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

func explicitRegistryHost(host string) bool {
	name := host
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		name = parsed
	}
	name = strings.Trim(name, "[]")
	return name == "localhost" || net.ParseIP(name) != nil || strings.Contains(name, ".")
}

func loopbackRegistry(host string) bool {
	name := host
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		name = parsed
	}
	name = strings.Trim(name, "[]")
	if name == "localhost" {
		return true
	}
	ip := net.ParseIP(name)
	return ip != nil && ip.IsLoopback()
}
