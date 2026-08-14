package projectconfig

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const Filename = ".vm.cfg"

type Config struct {
	Path     string
	StateDir string
}

type fileConfig struct {
	StateDir *string `yaml:"state-dir,omitempty"`
}

func Discover(startDir string) (Config, error) {
	if startDir == "" {
		var err error
		startDir, err = os.Getwd()
		if err != nil {
			return Config{}, fmt.Errorf("get working directory: %w", err)
		}
	}
	dir, err := filepath.Abs(startDir)
	if err != nil {
		return Config{}, fmt.Errorf("resolve config search directory: %w", err)
	}
	for {
		path := filepath.Join(dir, Filename)
		_, err := os.Stat(path)
		switch {
		case err == nil:
			return Load(path)
		case !os.IsNotExist(err):
			return Config{}, fmt.Errorf("inspect %s: %w", path, err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return Config{}, nil
		}
		dir = parent
	}
}

func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open %s: %w", path, err)
	}
	defer file.Close()

	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(true)
	var raw fileConfig
	if err := decoder.Decode(&raw); err != nil {
		if err == io.EOF {
			return Config{}, fmt.Errorf("parse %s: configuration is empty", path)
		}
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Config{}, fmt.Errorf("parse %s: multiple YAML documents are not supported", path)
		}
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}

	config := Config{Path: path}
	if raw.StateDir != nil {
		if strings.TrimSpace(*raw.StateDir) == "" {
			return Config{}, fmt.Errorf("parse %s: state-dir must not be empty", path)
		}
		config.StateDir = *raw.StateDir
		if !filepath.IsAbs(config.StateDir) {
			config.StateDir = filepath.Join(filepath.Dir(path), config.StateDir)
		}
		config.StateDir = filepath.Clean(config.StateDir)
	}
	return config, nil
}
