package disk

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/awrenn/vm/internal/domain"
)

type Cloner interface {
	Clone(context.Context, domain.Image, string) (string, error)
	Copy(context.Context, string, string) (string, error)
}

func (q QEMUImg) Copy(ctx context.Context, source, machineDir string) (string, error) {
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		return "", fmt.Errorf("create cloned machine disk directory: %w", err)
	}
	destination := filepath.Join(machineDir, "disk.qcow2")
	if err := q.Run(ctx, "qemu-img", "convert", "-O", "qcow2", source, destination); err != nil {
		return "", fmt.Errorf("copy machine disk: %w", err)
	}
	return destination, nil
}

type QEMUImg struct {
	Run func(context.Context, string, ...string) error
}

func NewQEMUImg() QEMUImg {
	return QEMUImg{Run: func(ctx context.Context, name string, args ...string) error {
		if output, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w: %s", name, err, output)
		}
		return nil
	}}
}

func (q QEMUImg) Clone(ctx context.Context, image domain.Image, machineDir string) (string, error) {
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		return "", fmt.Errorf("create machine disk directory: %w", err)
	}
	destination := filepath.Join(machineDir, "disk.qcow2")
	if err := q.Run(ctx, "qemu-img", "create", "-f", "qcow2", "-F", image.Format, "-b", image.DiskPath, destination); err != nil {
		return "", fmt.Errorf("clone image %q: %w", image.Tag, err)
	}
	return destination, nil
}
