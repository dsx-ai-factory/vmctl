// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package packer isolates Packer execution and manifest semantics behind a
// semantic interface. Callers request an image build; only this package knows
// Packer commands, environment variables, and manifest layout.
package packer

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	Entrypoint   = "Image.pkr.hcl"
	ManifestName = "packer-manifest.json"
)

type Client interface {
	Inspect(context.Context, InspectRequest) (Recipe, error)
	Build(context.Context, BuildRequest) (Artifact, error)
}

type InspectRequest struct {
	Directory string
}

// Recipe is image metadata owned by Image.pkr.hcl rather than by a caller.
type Recipe struct {
	Parent string
}

type BuildRequest struct {
	Directory string
	Variables map[string]string
}

type Artifact struct {
	Source            string
	DiskPath          string
	Format            string
	Architecture      string
	CPUModel          string
	CPUs              int
	MemoryMiB         int
	BootOnceNetwork   bool
	SSHUser           string
	ProbeRegistration string
	HasProbes         bool
}

type Operation string

const OperationBuild Operation = "packer.build"

type Stage string

const (
	StageInspect    Stage = "inspect"
	StageInitialize Stage = "initialize"
	StageBuild      Stage = "build"
)

type RecipeProblem string

const (
	RecipeMalformedOutput RecipeProblem = "malformed-inspect-output"
	RecipeInvalidParent   RecipeProblem = "invalid-parent"
)

type RecipeError struct {
	Problem RecipeProblem
	Field   string
	Cause   error
}

func (e *RecipeError) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("Packer recipe %s (%s)", e.Problem, e.Field)
	}
	return fmt.Sprintf("Packer recipe %s", e.Problem)
}

func (e *RecipeError) Unwrap() error { return e.Cause }

var ErrNotInstalled = errors.New("packer is not installed")

type CommandError struct {
	Stage      Stage
	Executable string
	Missing    bool
	Cause      error
}

func (e *CommandError) Error() string {
	return fmt.Sprintf("%s with %s: %v", e.Stage, e.Executable, e.Cause)
}

func (e *CommandError) Unwrap() error { return e.Cause }

func (e *CommandError) Is(target error) bool {
	return target == ErrNotInstalled && e.Missing || errors.Is(e.Cause, target)
}

type ManifestProblem string

const (
	ManifestNotFound      ManifestProblem = "not-found"
	ManifestMalformedJSON ManifestProblem = "malformed-json"
	ManifestNoBuild       ManifestProblem = "no-completed-build"
	ManifestNoDisk        ManifestProblem = "no-disk-artifact"
	ManifestInvalidField  ManifestProblem = "invalid-field"
)

type ManifestError struct {
	Problem  ManifestProblem
	Path     string
	Field    string
	Received string
	Expected string
	Cause    error
}

func (e *ManifestError) Error() string {
	if e.Field != "" {
		return fmt.Sprintf("Packer manifest %s at %s (%s)", e.Problem, e.Path, e.Field)
	}
	return fmt.Sprintf("Packer manifest %s at %s", e.Problem, e.Path)
}

func (e *ManifestError) Unwrap() error { return e.Cause }

type Action struct {
	Sequence  int
	Operation Operation
	Request   BuildRequest
	At        time.Time
}
