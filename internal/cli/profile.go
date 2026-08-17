package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	vmprofile "github.com/awrenn/vm/internal/profile"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func (c *CLI) profile(args []string) int {
	if len(args) == 0 {
		return c.profileList(nil)
	}
	switch args[0] {
	case "list", "ls":
		return c.profileList(args[1:])
	case "inspect":
		return c.profileInspect(args[1:])
	case "build":
		return c.profileBuild(args[1:])
	default:
		return c.usageFail(unknownSubcommand("profile", args[0], "build, inspect, list, or ls"))
	}
}

func (c *CLI) profiles(args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm profiles", args, "vm profiles"))
	}
	return c.profileList(nil)
}

func (c *CLI) profileList(args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm profile list", args, "vm profile list"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	definitions, err := c.Profiles.List(ctx)
	if err != nil {
		return c.fail(profileOperationError("profile suites could not be listed", "", err))
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tIMAGE\tVERSION\tSTATUS\tDESCRIPTION")
	for _, definition := range definitions {
		imageName, version, status := "-", "-", "legacy"
		if definition.Image.Name != "" {
			imageName = definition.Image.Name
			image, resolveErr := c.Store.ResolveImage(imageName)
			switch {
			case errors.Is(resolveErr, identifier.ErrNotFound):
				status = "missing"
			case resolveErr != nil:
				return c.fail(resolveErr)
			default:
				version = fmt.Sprintf("v%d", image.Version)
				if profileImageMatches(image, definition) {
					status = "built"
				} else {
					status = "stale"
				}
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", definition.Name, imageName, version, status, definition.Description)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) profileInspect(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("profile", "vm profile inspect", "vm profile inspect <suite/profile>"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	definition, err := c.Profiles.Resolve(ctx, args[0])
	if err != nil {
		return c.fail(profileOperationError("profile could not be inspected", args[0], err))
	}
	data, err := json.MarshalIndent(definition, "", "  ")
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, string(data))
	return 0
}

func (c *CLI) profileBuild(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("profile", "vm profile build", "vm profile build <suite/profile>"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	definition, err := c.Profiles.Resolve(ctx, args[0])
	if err != nil {
		return c.fail(profileOperationError("profile could not be resolved", args[0], err))
	}
	if definition.Suite == "" || definition.Image.Name == "" || definition.Image.Build == "" {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "profile does not contain an embedded image build", Fields: []diagnostic.Field{{Label: "profile", Value: definition.Name}}, Hint: "select a qualified profile supplied by an embedded suite"})
	}
	if err := c.Store.CheckImageBuild(definition.Image.Name); err != nil {
		return c.fail(err)
	}
	temporaryParent := filepath.Join(c.Store.Dir(), "tmp")
	if err := os.MkdirAll(temporaryParent, 0o700); err != nil {
		return c.fail(profileBuildStorageError(temporaryParent, err))
	}
	temporary, err := os.MkdirTemp(temporaryParent, "profile-build-")
	if err != nil {
		return c.fail(profileBuildStorageError(temporaryParent, err))
	}
	defer os.RemoveAll(temporary)
	archivePath := filepath.Join(temporary, "context.tar")
	archive, err := os.OpenFile(archivePath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return c.fail(profileBuildStorageError(archivePath, err))
	}
	limited := &maximumWriter{Writer: archive, Remaining: vmprofile.MaximumBuildContextBytes}
	streamErr := c.Profiles.WriteBuildContext(ctx, definition.Name, limited)
	if streamErr == nil {
		streamErr = archive.Sync()
	}
	if streamErr == nil {
		_, streamErr = archive.Seek(0, io.SeekStart)
	}
	if streamErr != nil {
		_ = archive.Close()
		return c.fail(profileOperationError("profile build context could not be loaded", definition.Name, streamErr))
	}
	buildDirectory := filepath.Join(temporary, "build")
	if err := vmprofile.ExtractBuildContext(archive, buildDirectory, definition.BuildDigest); err != nil {
		_ = archive.Close()
		return c.fail(profileOperationError("profile build context is invalid", definition.Name, err))
	}
	if err := archive.Close(); err != nil {
		return c.fail(profileBuildStorageError(archivePath, err))
	}
	sshIdentity, err := identity.Ensure(filepath.Join(c.Store.Dir(), "ssh"))
	if err != nil {
		return c.fail(err)
	}
	image, err := c.Builder.Build(ctx, buildDirectory, map[string]string{
		"vm_ssh_authorized_key":   strings.TrimSpace(sshIdentity.PublicKey),
		"vm_ssh_private_key_file": sshIdentity.PrivateKeyPath,
	})
	if err != nil {
		return c.fail(err)
	}
	if image.Arch != "" && definition.Arch != "" && image.Arch != definition.Arch {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "profile image architecture does not match its defaults", Fields: []diagnostic.Field{{Label: "profile", Value: definition.Name}, {Label: "profile architecture", Value: definition.Arch}, {Label: "image architecture", Value: image.Arch}}, Hint: "correct the embedded Packer manifest metadata"})
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	image.ID, image.Tag, image.CreatedAt = id, definition.Image.Name, time.Now().UTC()
	image.ProfileSuite, image.ProfileName = definition.Suite, definition.LocalName
	image.ProfileProtocol = definition.ProtocolVersion
	image.ProfileDefinitionDigest, image.ProfileBuildDigest = definition.DefinitionDigest, definition.BuildDigest
	image, err = c.Store.PublishImage(image)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

type maximumWriter struct {
	Writer    io.Writer
	Remaining int64
}

func (w *maximumWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.Remaining {
		return 0, errors.New("profile build context exceeds the maximum size")
	}
	written, err := w.Writer.Write(data)
	w.Remaining -= int64(written)
	return written, err
}

func profileImageMatches(image domain.Image, definition profileapi.Definition) bool {
	return image.ProfileSuite == definition.Suite && image.ProfileName == definition.LocalName &&
		image.ProfileProtocol == definition.ProtocolVersion &&
		image.ProfileDefinitionDigest == definition.DefinitionDigest &&
		image.ProfileBuildDigest == definition.BuildDigest
}

func (c *CLI) resolveProfileImage(ctx context.Context, profileName, explicitImage string, imageRequired bool) (*profileapi.Definition, *domain.Image, error) {
	var definition *profileapi.Definition
	if profileName != "" {
		resolved, err := c.Profiles.Resolve(ctx, profileName)
		if err != nil {
			return nil, nil, profileOperationError("profile could not be resolved", profileName, err)
		}
		definition = &resolved
	}
	imageTarget := explicitImage
	profileDefault := false
	if imageTarget == "" && definition != nil && definition.Image.Name != "" {
		imageTarget = definition.Image.Name
		profileDefault = true
	}
	if imageTarget == "" {
		if imageRequired {
			return definition, nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image is required", Fields: []diagnostic.Field{{Label: "expected", Value: "an explicit image or a profile with an embedded image"}}}
		}
		return definition, nil, nil
	}
	image, err := c.Store.ResolveImage(imageTarget)
	if err != nil {
		if profileDefault && errors.Is(err, identifier.ErrNotFound) {
			return definition, nil, profileImageBuildRequired(*definition, "profile image has not been built")
		}
		return definition, nil, err
	}
	if profileDefault && !profileImageMatches(image, *definition) {
		return definition, nil, profileImageBuildRequired(*definition, "profile image build is stale")
	}
	if definition != nil && definition.Suite != "" && definition.Arch != "" && image.Arch != "" && definition.Arch != image.Arch {
		return definition, nil, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "image architecture is incompatible with the profile", Fields: []diagnostic.Field{{Label: "profile", Value: definition.Name}, {Label: "profile architecture", Value: definition.Arch}, {Label: "image", Value: image.Tag}, {Label: "image architecture", Value: image.Arch}}, Hint: "select a compatible image or correct the profile defaults"}
	}
	return definition, &image, nil
}

func profileImageBuildRequired(definition profileapi.Definition, summary string) error {
	return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: summary, Fields: []diagnostic.Field{{Label: "profile", Value: definition.Name}, {Label: "expected image", Value: definition.Image.Name}, {Label: "recipe digest", Value: definition.BuildDigest}}, Hint: fmt.Sprintf("run 'vm profile build %s'", definition.Name)}
}

func profileNICCountError(definition profileapi.Definition, observed int) error {
	roles := make([]string, 0, len(definition.NICs))
	required := 0
	for _, nic := range definition.NICs {
		role := nic.Role
		if nic.Optional {
			role += " (optional)"
		} else {
			required++
		}
		roles = append(roles, role)
	}
	fields := []diagnostic.Field{{Label: "profile", Value: definition.Name}, {Label: "required NIC count", Value: fmt.Sprint(required)}}
	if required != len(definition.NICs) {
		fields = append(fields, diagnostic.Field{Label: "maximum NIC count", Value: fmt.Sprint(len(definition.NICs))})
	}
	fields = append(fields, diagnostic.Field{Label: "received NIC count", Value: fmt.Sprint(observed)}, diagnostic.Field{Label: "NIC roles", Value: strings.Join(roles, ", ")})
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network attachments do not satisfy the profile", Fields: fields, Hint: "provide networks in profile NIC role order; omit only trailing optional roles"}
}

func profileNICCountValid(definition profileapi.Definition, observed int) bool {
	required := 0
	for _, nic := range definition.NICs {
		if !nic.Optional {
			required++
		}
	}
	return observed >= required && observed <= len(definition.NICs)
}

func profileOperationError(summary, name string, cause error) error {
	fields := []diagnostic.Field{}
	if name != "" {
		fields = append(fields, diagnostic.Field{Label: "profile", Value: name})
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: fields, Cause: cause}
}

func profileBuildStorageError(path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "profile build workspace could not be prepared", Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: cause}
}
