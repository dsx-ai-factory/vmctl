package disk

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/subprocess"
)

type Cloner interface {
	Clone(context.Context, domain.Image, string) (string, error)
	Copy(context.Context, string, string) (string, error)
}

func (q QEMUImg) Copy(ctx context.Context, source, machineDir string) (string, error) {
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		return "", diskPathError("machine storage directory cannot be created", machineDir, err)
	}
	destination := filepath.Join(machineDir, "disk.qcow2")
	if err := q.Run(ctx, "qemu-img", "convert", "-O", "qcow2", source, destination); err != nil {
		return "", diskToolError("machine disk could not be copied", destination, err)
	}
	return destination, nil
}

type QEMUImg struct {
	Run func(context.Context, string, ...string) error
}

func NewQEMUImg() QEMUImg {
	return QEMUImg{Run: func(ctx context.Context, name string, args ...string) error {
		operation := "qemu-img command"
		if len(args) != 0 && (args[0] == "create" || args[0] == "convert") {
			operation = "qemu-img " + args[0]
		}
		return subprocess.Run(ctx, subprocess.Spec{Operation: operation, Executable: name, Arguments: args})
	}}
}

func (q QEMUImg) Clone(ctx context.Context, image domain.Image, machineDir string) (string, error) {
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		return "", diskPathError("machine storage directory cannot be created", machineDir, err)
	}
	destination := filepath.Join(machineDir, "disk.qcow2")
	if err := q.Run(ctx, "qemu-img", "create", "-f", "qcow2", "-F", image.Format, "-b", image.DiskPath, destination); err != nil {
		structured := diskToolError("machine disk overlay could not be created", destination, err)
		structured.Fields = append([]diagnostic.Field{{Label: "image", Value: image.Tag}}, structured.Fields...)
		return "", structured
	}
	return destination, nil
}

func diskPathError(summary, path string, cause error) error {
	reason := "filesystem error"
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		reason, code = "permission denied", diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "reason", Value: reason}}, Hint: "verify ownership and permissions for the state directory", Cause: cause}
}

func diskToolError(summary, destination string, cause error) *diagnostic.Error {
	if errors.Is(cause, exec.ErrNotFound) || errors.Is(cause, os.ErrNotExist) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine disk tool is not installed", Fields: []diagnostic.Field{{Label: "required executable", Value: "qemu-img"}}, Hint: "install qemu-img and retry", Cause: cause}
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "destination", Value: destination}, {Label: "disk tool", Value: "qemu-img"}}, Cause: cause}
}
