package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	vmprofile "github.com/awrenn/vm/internal/profile"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func (c *CLI) profile(args []string) int {
	if len(args) == 0 {
		return c.profileList(nil)
	}
	return c.usageFail(unknownSubcommand("profile", args[0], "build, inspect, list, or ls"))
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
	image, err := vmprofile.NewBuildService(c.Profiles, c.imageService(), c.Store.Dir()).Build(ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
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

func profileOperationError(summary, name string, cause error) error {
	fields := []diagnostic.Field{}
	if name != "" {
		fields = append(fields, diagnostic.Field{Label: "profile", Value: name})
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: fields, Cause: cause}
}
