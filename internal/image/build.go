package image

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/imageartifact"
)

type BuildRequest struct {
	Tag       string
	Directory string
	Parent    string
}

func (s ImageService) Build(ctx context.Context, request BuildRequest) (domain.Image, error) {
	if s.Store == nil {
		return domain.Image{}, invalidOperation("image store is unavailable")
	}
	if s.Builder == nil {
		return domain.Image{}, invalidOperation("image builder is unavailable")
	}
	if request.Tag == "" {
		return domain.Image{}, invalidOperation("image build tag is empty")
	}
	if request.Directory == "" {
		return domain.Image{}, invalidOperation("image build directory is empty")
	}
	if s.newIdentifier == nil || s.now == nil || s.ensureIdentity == nil {
		return domain.Image{}, invalidOperation("image build dependencies are unavailable")
	}
	if err := s.Store.CheckImageBuild(ctx, request.Tag); err != nil {
		return domain.Image{}, err
	}
	var parent *domain.Image
	if request.Parent != "" {
		resolved, err := s.Store.ResolveImage(ctx, request.Parent)
		if err != nil {
			return domain.Image{}, err
		}
		if !resolved.Managed {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "layered image parent must be managed by vm", Fields: []diagnostic.Field{{Label: "parent image", Value: request.Parent}, {Label: "artifact", Value: resolved.DiskPath}}, Hint: "import or rebuild the parent image before using '--from'"}
		}
		if resolved.IdentityVersion < imageartifact.LegacyIdentityVersion {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "layered image parent uses a legacy local identity", Fields: []diagnostic.Field{{Label: "parent image", Value: request.Parent}, {Label: "identity version", Value: fmt.Sprint(resolved.IdentityVersion)}}, Hint: "rebuild the parent image before using '--from'"}
		}
		chain, err := s.Store.ResolveImageChain(ctx, resolved)
		if err != nil {
			return domain.Image{}, err
		}
		for _, layer := range chain {
			if err := s.Store.VerifyImage(layer); err != nil {
				return domain.Image{}, err
			}
		}
		parent = &resolved
	}
	id, err := s.newIdentifier()
	if err != nil {
		return domain.Image{}, err
	}
	createdAt := s.now().UTC()
	// Revalidate immediately before the first filesystem or builder effect. The
	// store repeats this guard transactionally when publication reaches SQLite.
	if err := s.Store.CheckImageBuild(ctx, request.Tag); err != nil {
		return domain.Image{}, err
	}
	sshIdentity, err := s.ensureIdentity(ctx, filepath.Join(s.Store.Dir(), "ssh"))
	if err != nil {
		return domain.Image{}, err
	}
	image, err := s.Builder.Build(ctx, request.Directory, map[string]string{
		"vm_ssh_authorized_key":   strings.TrimSpace(sshIdentity.PublicKey),
		"vm_ssh_private_key_file": sshIdentity.PrivateKeyPath,
	}, parent)
	if err != nil {
		return domain.Image{}, err
	}
	if parent == nil && image.ParentHash != "" {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image builder returned an unexpected parent reference", Fields: []diagnostic.Field{{Label: "parent hash", Value: image.ParentHash}}}
	}
	if parent != nil && image.ParentHash != parent.Hash {
		return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image builder returned the wrong parent reference", Fields: []diagnostic.Field{{Label: "selected parent", Value: parent.Hash}, {Label: "built parent", Value: image.ParentHash}}}
	}
	image.ID, image.Tag, image.CreatedAt = id, request.Tag, createdAt
	return s.Store.PublishImage(ctx, image)
}
