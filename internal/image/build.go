package image

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/awrenn/vm/internal/domain"
)

type BuildRequest struct {
	Tag       string
	Directory string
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
	})
	if err != nil {
		return domain.Image{}, err
	}
	image.ID, image.Tag, image.CreatedAt = id, request.Tag, createdAt
	return s.Store.PublishImage(ctx, image)
}
