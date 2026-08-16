package profile

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	profileapi "github.com/awrenn/vm/pkg/profile"
)

const (
	MaximumBuildContextBytes = 64 << 20
	maximumBuildContextFiles = 4096
	maximumBuildContextFile  = 16 << 20
)

func ExtractBuildContext(source io.Reader, destination, expectedDigest string) error {
	if err := os.Mkdir(destination, 0o700); err != nil {
		return fmt.Errorf("create profile build directory: %w", err)
	}
	limited := &io.LimitedReader{R: source, N: MaximumBuildContextBytes + 1}
	reader := tar.NewReader(limited)
	seen := make(map[string]struct{})
	files := 0
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read profile build context: %w", err)
		}
		if limited.N <= 0 {
			return errors.New("profile build context exceeds the maximum size")
		}
		name := strings.TrimSuffix(header.Name, "/")
		if name == "" || path.IsAbs(name) || !fs.ValidPath(name) || path.Clean(name) != name {
			return fmt.Errorf("profile build context contains invalid path %q", header.Name)
		}
		if _, exists := seen[name]; exists {
			return fmt.Errorf("profile build context repeats path %q", name)
		}
		seen[name] = struct{}{}
		files++
		if files > maximumBuildContextFiles {
			return errors.New("profile build context contains too many entries")
		}
		target := filepath.Join(destination, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return fmt.Errorf("create profile build directory entry: %w", err)
			}
		case tar.TypeReg, tar.TypeRegA:
			if header.Size < 0 || header.Size > maximumBuildContextFile {
				return fmt.Errorf("profile build file %q exceeds the maximum size", name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
				return fmt.Errorf("create profile build parent directory: %w", err)
			}
			mode := os.FileMode(0o600)
			if header.Mode&0o111 != 0 {
				mode = 0o700
			}
			file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return fmt.Errorf("create profile build file %q: %w", name, err)
			}
			_, copyErr := io.CopyN(file, reader, header.Size)
			closeErr := file.Close()
			if copyErr != nil {
				return fmt.Errorf("extract profile build file %q: %w", name, copyErr)
			}
			if closeErr != nil {
				return fmt.Errorf("close profile build file %q: %w", name, closeErr)
			}
		default:
			return fmt.Errorf("profile build context contains unsupported entry %q", name)
		}
	}
	trailing, err := io.ReadAll(limited)
	if err != nil {
		return fmt.Errorf("read profile build context trailer: %w", err)
	}
	if limited.N <= 0 {
		return errors.New("profile build context exceeds the maximum size")
	}
	for _, value := range trailing {
		if value != 0 {
			return errors.New("profile build context contains unexpected trailing data")
		}
	}
	if _, err := os.Stat(filepath.Join(destination, "Image.pkr.hcl")); err != nil {
		return fmt.Errorf("profile build context has no Image.pkr.hcl: %w", err)
	}
	digest, err := profileapi.DigestBuildContext(os.DirFS(destination), ".")
	if err != nil {
		return fmt.Errorf("digest extracted profile build context: %w", err)
	}
	if digest != expectedDigest {
		return fmt.Errorf("profile build context digest mismatch: got %s, want %s", digest, expectedDigest)
	}
	return nil
}
