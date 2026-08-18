package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/imageartifact"
	"github.com/awrenn/vm/internal/ociregistry"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
)

const maximumRegistrySecretSize = 64 << 10

func (c *CLI) imageLogin(args []string, username string, passwordStdin bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("registry host", "vm image login", "vm image login <registry> --username <user> --password-stdin"))
	}
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm image login", []string{args[1]}, "vm image login <registry> --username <user> --password-stdin"))
	}
	registryHost := args[0]
	if username == "" {
		return c.usageFail(requiredInput("registry username", "vm image login", "vm image login <registry> --username <user> --password-stdin"))
	}
	if strings.ContainsAny(username, "\x00\r\n") {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "registry username is invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm image login"}, {Label: "expected", Value: "one non-empty line"}}})
	}
	var err error
	registry, err := ociregistry.ParseRegistry(registryHost)
	if err != nil {
		return c.usageFail(registryInputError("vm image login", registryHost, err))
	}
	if !passwordStdin {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "registry secret source is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm image login"}, {Label: "expected option", Value: "--password-stdin"}}, Hint: "pipe the registry token or password through standard input"})
	}
	secret, err := readRegistrySecret(c.Stdin)
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "registry secret could not be read", Fields: []diagnostic.Field{{Label: "registry", Value: registry.Name()}}, Hint: "provide one non-empty token or password through standard input", Cause: err})
	}
	store, err := ociregistry.DefaultCredentialStore()
	if err != nil {
		return c.fail(registryCredentialError("registry credentials could not be stored", registry.Name(), err))
	}
	if err := store.Save(registry.Name(), ociregistry.Credential{Username: username, Secret: secret}); err != nil {
		return c.fail(registryCredentialError("registry credentials could not be stored", registry.Name(), err))
	}
	fmt.Fprintln(c.Stdout, registry.Name())
	return 0
}

func (c *CLI) imageLogout(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("registry host", "vm image logout", "vm image logout <registry>"))
	}
	registry, err := ociregistry.ParseRegistry(args[0])
	if err != nil {
		return c.usageFail(registryInputError("vm image logout", args[0], err))
	}
	store, err := ociregistry.DefaultCredentialStore()
	if err != nil {
		return c.fail(registryCredentialError("registry credentials could not be removed", registry.Name(), err))
	}
	removed, err := store.Delete(registry.Name())
	if err != nil {
		return c.fail(registryCredentialError("registry credentials could not be removed", registry.Name(), err))
	}
	if !removed {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "registry login was not found", Fields: []diagnostic.Field{{Label: "registry", Value: registry.Name()}}, Hint: "run 'vm image login' before accessing a private registry"})
	}
	fmt.Fprintln(c.Stdout, registry.Name())
	return 0
}

func (c *CLI) imagePush(args []string, replace bool) int {
	if len(args) < 2 {
		return c.usageFail(requiredInput("image and remote reference", "vm image push", "vm image push <name|hash> <registry/repository:tag> [--replace]"))
	}
	if len(args) > 2 {
		return c.usageFail(unexpectedArguments("vm image push", []string{args[2]}, "vm image push <name|hash> <registry/repository:tag> [--replace]"))
	}
	target, rawReference := args[0], args[1]
	var err error
	reference, err := ociregistry.ParseReference(rawReference, true)
	if err != nil {
		return c.usageFail(registryInputError("vm image push", rawReference, err))
	}
	image, err := c.Store.ResolveImage(target)
	if err != nil {
		return c.fail(err)
	}
	if err := c.Store.VerifyImage(image); err != nil {
		return c.fail(err)
	}
	temporaryDirectory, err := c.registryTemporaryDirectory("push")
	if err != nil {
		return c.fail(err)
	}
	defer os.RemoveAll(temporaryDirectory)
	artifactPath := filepath.Join(temporaryDirectory, "image.vmi")
	artifact, err := os.OpenFile(artifactPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return c.fail(registryTemporaryError(temporaryDirectory, err))
	}
	fmt.Fprintf(c.Stderr, "Exporting %s for %s\n", target, reference.Name())
	writeErr := imageartifact.Write(artifact, image)
	if writeErr == nil {
		writeErr = artifact.Sync()
	}
	if closeErr := artifact.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return c.fail(registryOperationError("image could not be prepared for registry push", reference, writeErr))
	}
	service, err := registryService()
	if err != nil {
		return c.fail(registryCredentialError("registry credentials could not be loaded", reference.Context().RegistryStr(), err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	fmt.Fprintf(c.Stderr, "Pushing %s\n", reference.Name())
	metadata, err := service.Push(ctx, reference, artifactPath, image.Hash, image.Arch, replace)
	if err != nil {
		return c.fail(registryOperationError("image could not be pushed", reference, err))
	}
	fmt.Fprintln(c.Stdout, metadata.ManifestDigest)
	return 0
}

func (c *CLI) imagePull(args []string, tag string, replace bool) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("remote image reference", "vm image pull", "vm image pull <registry/repository:tag|@digest> [--tag <name>] [--replace]"))
	}
	if len(args) > 1 {
		return c.usageFail(unexpectedArguments("vm image pull", []string{args[1]}, "vm image pull <registry/repository:tag|@digest> [--tag <name>] [--replace]"))
	}
	rawReference := args[0]
	var err error
	reference, err := ociregistry.ParseReference(rawReference, false)
	if err != nil {
		return c.usageFail(registryInputError("vm image pull", rawReference, err))
	}
	if tag == "" {
		tag = ociregistry.LocalName(reference)
	}
	temporaryDirectory, err := c.registryTemporaryDirectory("pull")
	if err != nil {
		return c.fail(err)
	}
	defer os.RemoveAll(temporaryDirectory)
	service, err := registryService()
	if err != nil {
		return c.fail(registryCredentialError("registry credentials could not be loaded", reference.Context().RegistryStr(), err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	fmt.Fprintf(c.Stderr, "Pulling %s\n", reference.Name())
	artifactPath := filepath.Join(temporaryDirectory, "image.vmi")
	metadata, err := service.Pull(ctx, reference, artifactPath)
	if err != nil {
		return c.fail(registryOperationError("image could not be pulled", reference, err))
	}
	artifact, err := os.Open(artifactPath)
	if err != nil {
		return c.fail(registryTemporaryError(temporaryDirectory, err))
	}
	published, publishErr := c.publishImageArtifact(artifact, reference.Name(), tag, replace, metadata.VMHash, metadata.Arch)
	closeErr := artifact.Close()
	if publishErr != nil {
		return c.fail(publishErr)
	}
	if closeErr != nil {
		return c.fail(registryTemporaryError(temporaryDirectory, closeErr))
	}
	fmt.Fprintln(c.Stdout, published.Hash)
	return 0
}

func registryService() (ociregistry.Service, error) {
	store, err := ociregistry.DefaultCredentialStore()
	if err != nil {
		return ociregistry.Service{}, err
	}
	return ociregistry.Service{Keychain: ociregistry.StoreKeychain{Store: store, Fallback: authn.DefaultKeychain}}, nil
}

func (c *CLI) registryTemporaryDirectory(operation string) (string, error) {
	parent := filepath.Join(c.Store.Dir(), "tmp")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", registryTemporaryError(parent, err)
	}
	directory, err := os.MkdirTemp(parent, ".registry-"+operation+"-")
	if err != nil {
		return "", registryTemporaryError(parent, err)
	}
	return directory, nil
}

func readRegistrySecret(reader io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, maximumRegistrySecretSize+1))
	if err != nil {
		return "", err
	}
	if len(data) > maximumRegistrySecretSize {
		return "", fmt.Errorf("registry secret exceeds %d bytes", maximumRegistrySecretSize)
	}
	data = bytes.TrimSuffix(data, []byte("\n"))
	data = bytes.TrimSuffix(data, []byte("\r"))
	if len(data) == 0 || bytes.IndexByte(data, 0) >= 0 || bytes.ContainsAny(data, "\r\n") {
		return "", fmt.Errorf("registry secret must be one non-empty line")
	}
	return string(data), nil
}

func registryInputError(command, received string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "registry reference is invalid", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "received reference", Value: received}, {Label: "problem", Value: cause.Error()}}}
}

func registryCredentialError(summary, registry string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "registry", Value: registry}}, Hint: "inspect the owner-only vm registry credential file and retry", Cause: cause}
}

func registryTemporaryError(path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary registry transfer storage is unavailable", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Hint: "verify the state directory permissions and available space", Cause: cause}
}

func registryOperationError(summary string, reference name.Reference, cause error) error {
	code := diagnostic.CodeUnavailable
	hint := "verify registry reachability and retry"
	fields := []diagnostic.Field{{Label: "remote reference", Value: reference.Name()}}
	var conflict *ociregistry.TagConflictError
	switch {
	case errors.As(cause, &conflict):
		code, hint = diagnostic.CodeConflict, "retry with '--replace' to move the existing remote tag"
		fields = append(fields, diagnostic.Field{Label: "existing manifest", Value: conflict.Existing}, diagnostic.Field{Label: "requested manifest", Value: conflict.Wanted})
	case ociregistry.IsUnauthorized(cause):
		code = diagnostic.CodePermission
		hint = fmt.Sprintf("run 'vm image login %s' with credentials authorized for this repository", reference.Context().RegistryStr())
	case ociregistry.IsNotFound(cause):
		code, hint = diagnostic.CodeNotFound, "verify the repository, tag, or digest and retry"
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: fields, Hint: hint, Cause: cause}
}
