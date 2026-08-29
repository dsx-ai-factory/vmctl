// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestBuildPlanAssignsSingleParentLayers(t *testing.T) {
	library := t.TempDir()
	writeRecipe(t, library, "roots/base/build", "library/base", "")
	writeRecipe(t, library, "network/dhcp/build", "library/dhcp", "library/base")
	writeRecipe(t, library, "products/deep/build", "library/deep", "library/dhcp")
	writeRecipe(t, library, "network/nat/build", "library/nat", "library/base")

	plan, err := BuildPlan(library, 6)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, node := range plan.Nodes {
		got[node.Name] = node.Layer
	}
	want := map[string]int{"library/base": 0, "library/dhcp": 1, "library/deep": 2, "library/nat": 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("layers = %#v, want %#v", got, want)
	}
	if len(plan.Layers) != 7 || !reflect.DeepEqual(plan.Layers[1].Nodes, []string{"library/dhcp", "library/nat"}) {
		t.Fatalf("plan layers = %#v", plan.Layers)
	}
}

func TestLayerJSONOmitsEmptyNodes(t *testing.T) {
	encoded, err := json.Marshal(Layer{Layer: 6, Nodes: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(encoded), `{"layer":6}`; got != want {
		t.Fatalf("layer JSON = %s, want %s", got, want)
	}
}

func TestBuildPlanRejectsMissingParent(t *testing.T) {
	library := t.TempDir()
	recipe := writeRecipe(t, library, "network/dhcp/build", "library/dhcp", "library/base")
	_, err := BuildPlan(library, 6)
	want := "library image parent is not discoverable\n" +
		"  image: library/dhcp\n" +
		"  parent image: library/base\n" +
		"  hint: add the parent build directory or correct local.vm_from"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %q, want %q (recipe %s)", err, want, recipe)
	}
}

func TestBuildPlanRejectsCycle(t *testing.T) {
	library := t.TempDir()
	writeRecipe(t, library, "a/build", "library/a", "library/b")
	writeRecipe(t, library, "b/build", "library/b", "library/a")
	_, err := BuildPlan(library, 6)
	want := "library image parent graph contains a cycle\n" +
		"  cycle: library/a -> library/b -> library/a\n" +
		"  hint: give every image a finite single-parent ancestry"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestBuildPlanRejectsCollidingCISlugs(t *testing.T) {
	library := t.TempDir()
	writeRecipe(t, library, "flat/build", "library/network--dhcp", "")
	writeRecipe(t, library, "nested/build", "library/network/dhcp", "")
	_, err := BuildPlan(library, 6)
	want := "library image names have the same CI slug\n" +
		"  slug: network--dhcp\n" +
		"  first image: library/network--dhcp\n" +
		"  second image: library/network/dhcp\n" +
		"  hint: rename one image so slash encoding remains unique"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestBuildPlanRejectsLayerAboveMaximum(t *testing.T) {
	library := t.TempDir()
	writeRecipe(t, library, "zero/build", "library/zero", "")
	writeRecipe(t, library, "one/build", "library/one", "library/zero")
	writeRecipe(t, library, "two/build", "library/two", "library/one")
	_, err := BuildPlan(library, 1)
	want := "library image exceeds the supported CI layer\n" +
		"  image: library/two\n" +
		"  calculated layer: 2\n" +
		"  maximum layer: 1\n" +
		"  hint: raise the planner and fixed CI workflow limit together before adding this dependency depth"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestBuildPlanRejectsBuildWithoutRecipe(t *testing.T) {
	library := t.TempDir()
	build := filepath.Join(library, "network", "dhcp", "build")
	if err := os.MkdirAll(build, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := BuildPlan(library, 6)
	want := "library build directory contains no image recipe\n" +
		"  build directory: " + build + "\n" +
		"  expected filename: Image.pkr.hcl\n" +
		"  hint: add exactly one Image.pkr.hcl beneath the build directory"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %q, want %q", err, want)
	}
}

func TestRunMatrixEncodesLayerForCI(t *testing.T) {
	library := t.TempDir()
	writeRecipe(t, library, "roots/base/build", "library/base", "")
	writeRecipe(t, library, "network/dhcp/build", "library/network/dhcp", "library/base")
	var output bytes.Buffer
	err := run(context.Background(), []string{"--library-dir", library, "matrix", "1"}, &output, rejectingRunner{})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"include":[{"image":"network/dhcp","slug":"network--dhcp","build_dir":"library/network/dhcp/build","parent_image":"base","parent_slug":"base"}]}` + "\n"
	if output.String() != want {
		t.Fatalf("matrix = %q, want %q", output.String(), want)
	}
}

func TestRunBuildInvokesRepositoryVMForExactNode(t *testing.T) {
	library := t.TempDir()
	writeRecipe(t, library, "roots/base/build", "library/base", "")
	runner := &recordingRunner{}
	var output bytes.Buffer
	err := run(context.Background(), []string{"--library-dir", library, "build", "--vm", "/repo/build/bin/vm", "--state-dir", "/repo/.state", "base"}, &output, runner)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/repo/build/bin/vm", "--state-dir", "/repo/.state", "image", "build", "-t", "library/base", filepath.Join(library, "roots/base/build")}
	if !reflect.DeepEqual(runner.commands[0], want) {
		t.Fatalf("command = %#v, want %#v", runner.commands[0], want)
	}
	if output.String() != "library/base\n" {
		t.Fatalf("output = %q", output.String())
	}
}

type rejectingRunner struct{}

func (rejectingRunner) Run(context.Context, string, string, ...string) error {
	return errors.New("unexpected command")
}

type recordingRunner struct {
	commands [][]string
}

func (r *recordingRunner) Run(_ context.Context, _ string, executable string, arguments ...string) error {
	r.commands = append(r.commands, append([]string{executable}, arguments...))
	return nil
}

func writeRecipe(t *testing.T, library, relative, name, parent string) string {
	t.Helper()
	directory := filepath.Join(library, filepath.FromSlash(relative))
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{"locals {", `  vm_name = "` + name + `"`}
	if parent != "" {
		lines = append(lines, `  vm_from = "`+parent+`"`)
	}
	lines = append(lines, "}", "")
	path := filepath.Join(directory, recipeName)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
