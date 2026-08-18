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
	Build(context.Context, BuildRequest) (Artifact, error)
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
	StageInitialize Stage = "initialize"
	StageBuild      Stage = "build"
)

var ErrNotInstalled = errors.New("Packer is not installed")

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
