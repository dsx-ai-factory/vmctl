package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestExampleStacksOwnTheirImageBuildDirectories(t *testing.T) {
	type image struct {
		Build string `yaml:"build"`
	}
	type stack struct {
		Images map[string]image `yaml:"images"`
	}

	paths, err := filepath.Glob(filepath.Join("..", "..", "examples", "*", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var config stack
		if err := yaml.Unmarshal(data, &config); err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		if len(config.Images) == 0 {
			continue
		}
		exampleDir, err := filepath.Abs(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		for name, image := range config.Images {
			buildDir, err := filepath.Abs(filepath.Join(exampleDir, image.Build))
			if err != nil {
				t.Fatal(err)
			}
			relative, err := filepath.Rel(exampleDir, buildDir)
			if err != nil {
				t.Fatal(err)
			}
			if relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				t.Errorf("%s image %q imports build directory %q from another example", path, name, image.Build)
			}
		}
	}
}
