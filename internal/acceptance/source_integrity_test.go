package acceptance

import (
	"bufio"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestGoSourcesDoNotContainMergeConflictMarkers(t *testing.T) {
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".state", "vendor":
				return filepath.SkipDir
			}
			if filepath.Clean(path) == filepath.Join(root, "build") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" {
			return nil
		}
		file, err := os.Open(path)
		if err != nil {
			return err
		}
		scanner := bufio.NewScanner(file)
		for line := 1; scanner.Scan(); line++ {
			text := strings.TrimSuffix(scanner.Text(), "\r")
			if strings.HasPrefix(text, "<<<<<<< ") || strings.HasPrefix(text, "||||||| ") ||
				text == "=======" || strings.HasPrefix(text, ">>>>>>> ") {
				t.Errorf("%s:%d contains a merge conflict marker", path, line)
			}
		}
		scanErr := scanner.Err()
		closeErr := file.Close()
		if scanErr != nil {
			return scanErr
		}
		return closeErr
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestThirdPartyProcessBoundariesDoNotExpand(t *testing.T) {
	root := filepath.Join("..", "..")
	// These are the known process-boundary violations being migrated into
	// internal/tool. Keep this list explicit so a new shell-out cannot enter an
	// application package unnoticed, and remove entries as each vertical slice
	// is extracted.
	legacy := map[string]map[string]bool{
		"internal/build/packer.go":   {"os/exec": true, "github.com/awrenn/vm/internal/subprocess": true},
		"internal/cli/machine.go":    {"os/exec": true},
		"internal/disk/qemuimg.go":   {"os/exec": true, "github.com/awrenn/vm/internal/subprocess": true},
		"internal/host/doctor.go":    {"os/exec": true},
		"internal/host/setup.go":     {"os/exec": true, "github.com/awrenn/vm/internal/subprocess": true},
		"internal/network/export.go": {"os/exec": true},
		"internal/network/linux.go":  {"os/exec": true, "github.com/awrenn/vm/internal/subprocess": true},
		"internal/network/pair.go":   {"github.com/awrenn/vm/internal/subprocess": true},
		"internal/probe/ssh.go":      {"os/exec": true},
		"internal/shell/ssh.go":      {"os/exec": true},
		"internal/subprocess/run.go": {"os/exec": true},
	}
	guarded := map[string]bool{
		"os/exec": true,
		"github.com/awrenn/vm/internal/subprocess": true,
	}
	seen := make(map[string]map[string]bool)
	var violations []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", ".state", "vendor":
				return filepath.SkipDir
			}
			if filepath.Clean(path) == filepath.Join(root, "build") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		set := token.NewFileSet()
		file, err := parser.ParseFile(set, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			value, err := strconv.Unquote(spec.Path.Value)
			if err != nil || !guarded[value] {
				continue
			}
			if seen[relative] == nil {
				seen[relative] = make(map[string]bool)
			}
			seen[relative][value] = true
			if strings.HasPrefix(relative, "internal/tool/") || legacy[relative][value] {
				continue
			}
			position := set.Position(spec.Pos())
			violations = append(violations, filepath.ToSlash(position.Filename)+":"+strconv.Itoa(position.Line)+" imports "+value+" outside internal/tool")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, imports := range legacy {
		for name := range imports {
			if seen[path][name] {
				continue
			}
			violations = append(violations, path+" no longer imports "+name+"; remove its legacy boundary exception")
		}
	}
	sort.Strings(violations)
	for _, violation := range violations {
		t.Error(violation)
	}
}
