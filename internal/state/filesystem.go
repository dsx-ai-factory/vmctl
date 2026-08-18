package state

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"golang.org/x/sys/unix"
)

// openStateDirectory walks the state path one component at a time. Holding the
// returned descriptor makes subsequent state-file operations independent of
// path replacement, while O_NOFOLLOW rejects symlinks at every component.
func openStateDirectory(path string, owner sudoOwner, restoreOwner bool) (*os.File, bool, error) {
	clean := filepath.Clean(path)
	if !filepath.IsAbs(clean) {
		return nil, false, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state directory path must be absolute", Fields: []diagnostic.Field{{Label: "received path", Value: path}}}
	}

	fd, err := unix.Open(string(filepath.Separator), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, false, statePathError("state directory cannot be accessed", clean, err)
	}
	currentPath := string(filepath.Separator)
	directoryExisted := true
	components := strings.Split(strings.TrimPrefix(clean, string(filepath.Separator)), string(filepath.Separator))
	for index, component := range components {
		if component == "" {
			continue
		}
		componentPath := filepath.Join(currentPath, component)
		next, openErr := unix.Openat(fd, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		created := false
		if errors.Is(openErr, unix.ENOENT) {
			mkdirErr := unix.Mkdirat(fd, component, 0o700)
			if mkdirErr != nil && !errors.Is(mkdirErr, unix.EEXIST) {
				unix.Close(fd) //nolint:errcheck
				return nil, false, statePathError("state directory cannot be created", componentPath, mkdirErr)
			}
			created = mkdirErr == nil
			next, openErr = unix.Openat(fd, component, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		}
		if openErr != nil {
			found, exists := statePathTypeAt(fd, component)
			unix.Close(fd) //nolint:errcheck
			if exists && found != "directory" {
				return nil, false, unsafeStatePathError("state directory has an unsafe type", componentPath, "directory", found)
			}
			return nil, false, statePathError("state directory cannot be accessed", componentPath, openErr)
		}
		if created && restoreOwner {
			if chownErr := unix.Fchown(next, owner.uid, owner.gid); chownErr != nil {
				unix.Close(next) //nolint:errcheck
				unix.Close(fd)   //nolint:errcheck
				return nil, false, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "state directory ownership cannot be secured", Fields: []diagnostic.Field{{Label: "expected path", Value: componentPath}, {Label: "reason", Value: normalizedFilesystemReason(chownErr)}}, Cause: chownErr}
			}
		}
		if index == len(components)-1 && created {
			directoryExisted = false
		}
		unix.Close(fd) //nolint:errcheck
		fd = next
		currentPath = componentPath
	}
	return os.NewFile(uintptr(fd), clean), directoryExisted, nil
}

func openStateFile(directory *os.File, displayDir, name, summary string, flags int, mode uint32) (*os.File, error) {
	displayPath := filepath.Join(displayDir, name)
	fd, err := unix.Openat(int(directory.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, mode)
	if err != nil {
		found, exists := statePathTypeAt(int(directory.Fd()), name)
		if exists && found != "regular file" {
			return nil, unsafeStatePathError("state file has an unsafe type", displayPath, "regular file", found)
		}
		return nil, statePathError(summary, displayPath, err)
	}
	file := os.NewFile(uintptr(fd), displayPath)
	info, err := file.Stat()
	if err != nil {
		file.Close() //nolint:errcheck
		return nil, statePathError(summary, displayPath, err)
	}
	if !info.Mode().IsRegular() {
		file.Close() //nolint:errcheck
		return nil, unsafeStatePathError("state file has an unsafe type", displayPath, "regular file", fileType(info))
	}
	return file, nil
}

func openOptionalStateFile(directory *os.File, displayDir, name string) (*os.File, error) {
	file, err := openStateFile(directory, displayDir, name, "state file cannot be accessed", unix.O_RDONLY, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return file, err
}

func validateOptionalStateFiles(directory *os.File, displayDir string, names ...string) error {
	for _, name := range names {
		file, err := openOptionalStateFile(directory, displayDir, name)
		if err != nil {
			return err
		}
		if file != nil {
			if err := file.Close(); err != nil {
				return statePathError("state file cannot be accessed", filepath.Join(displayDir, name), err)
			}
		}
	}
	return nil
}

func statePathTypeAt(directoryFD int, name string) (string, bool) {
	var stat unix.Stat_t
	if err := unix.Fstatat(directoryFD, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return "", false
	}
	switch stat.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		return "directory", true
	case unix.S_IFREG:
		return "regular file", true
	case unix.S_IFLNK:
		return "symbolic link", true
	default:
		return "special file", true
	}
}

func unsafeStatePathError(summary, path, expected, found string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeCorrupt, Summary: summary,
		Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "expected type", Value: expected}, {Label: "found", Value: found}},
		Hint:   "inspect the state directory before retrying",
	}
}

func stateDatabaseAccessPath(directory *os.File) string {
	return fmt.Sprintf("/proc/self/fd/%d/%s", directory.Fd(), databaseName)
}
