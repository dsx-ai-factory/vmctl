// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package vmdconfig defines the typed configuration shared by one vm daemon
// request. It intentionally contains compiled defaults only; configuration
// loading and transport belong to the request boundary.
package vmdconfig

import (
	"math"
	"strconv"
	"time"

	"github.com/NVIDIA/vmctl/internal/compress"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/logging"
	"github.com/NVIDIA/vmctl/internal/registryhost"
)

// VMDConfig contains request-scoped daemon behavior, including logging, the
// optional default image registry, last-resort request and action ceilings,
// and the smaller budgets owned by individual daemon phases.
//
// The value is designed to be copied once per request. Callers must validate a
// complete snapshot before using it; zero values never imply defaults.
type VMDConfig struct {
	SnapshotMigrationBandwidthMiB int64             `json:"snapshot_migration_bandwidth_mib"`
	SnapshotCaptureWorkers        int               `json:"snapshot_capture_workers"`
	Compression                   compress.Settings `json:"compression"`
	LogLevel                      logging.Level     `json:"log_level"`
	DefaultImageRegistry          string            `json:"default_image_registry,omitempty"`
	RequestTimeout                time.Duration     `json:"request_timeout"`
	ActionTimeout                 time.Duration     `json:"action_timeout"`
	ReconciliationTimeout         time.Duration     `json:"reconciliation_timeout"`
	StartupReconciliationTimeout  time.Duration     `json:"startup_reconciliation_timeout"`
	ImageValidationTimeout        time.Duration     `json:"image_validation_timeout"`
	ImageBuildTimeout             time.Duration     `json:"image_build_timeout"`
	ImagePackTimeout              time.Duration     `json:"image_pack_timeout"`
	ImageUnpackTimeout            time.Duration     `json:"image_unpack_timeout"`
	ImagePullTimeout              time.Duration     `json:"image_pull_timeout"`
	ImagePushTimeout              time.Duration     `json:"image_push_timeout"`
	DiskCloneTimeout              time.Duration     `json:"disk_clone_timeout"`
	RuntimeLaunchTimeout          time.Duration     `json:"runtime_launch_timeout"`
	GracefulShutdownTimeout       time.Duration     `json:"graceful_shutdown_timeout"`
	ForcedShutdownTimeout         time.Duration     `json:"forced_shutdown_timeout"`
	RuntimeControlTimeout         time.Duration     `json:"runtime_control_timeout"`
	RuntimeObservationTimeout     time.Duration     `json:"runtime_observation_timeout"`
	NetworkOperationTimeout       time.Duration     `json:"network_operation_timeout"`
	NetworkNamespaceStopTimeout   time.Duration     `json:"network_namespace_stop_timeout"`
	DatabaseLockTimeout           time.Duration     `json:"database_lock_timeout"`
	PublicationTimeout            time.Duration     `json:"publication_timeout"`
	PowerRequestTimeout           time.Duration     `json:"power_request_timeout"`
	CleanupTimeout                time.Duration     `json:"cleanup_timeout"`
	FinalizationTimeout           time.Duration     `json:"finalization_timeout"`
	// StrictHostKeyChecking makes vm shell, vm cp, and SSH readiness probes
	// verify guest host keys against the managed known_hosts file. Off by
	// default: guest host keys are neither verified nor recorded.
	StrictHostKeyChecking bool `json:"strict_host_key_checking,omitempty"`
	// GracefulRestartEscalation selects what a BMC GracefulRestart does when
	// the target has not shut down within graceful_shutdown_timeout. Empty and
	// GracefulRestartEscalationNone fail the operation with ForceRestart
	// recommended; GracefulRestartEscalationForce restarts the target forcibly
	// within the same operation.
	GracefulRestartEscalation GracefulRestartEscalation `json:"graceful_restart_escalation,omitempty"`
}

// GracefulRestartEscalation is the BMC GracefulRestart policy for a target
// that ignores the graceful shutdown request.
type GracefulRestartEscalation string

const (
	// GracefulRestartEscalationNone fails the operation, recommending
	// ForceRestart to the caller. It is the default.
	GracefulRestartEscalationNone GracefulRestartEscalation = "none"
	// GracefulRestartEscalationForce restarts the target forcibly after the
	// graceful shutdown budget, as a platform does when no operating system
	// handles the power button (for example while the guest is in firmware).
	GracefulRestartEscalationForce GracefulRestartEscalation = "force"
)

// Valid reports whether the policy is empty or a supported value.
func (e GracefulRestartEscalation) Valid() bool {
	return e == "" || e == GracefulRestartEscalationNone || e == GracefulRestartEscalationForce
}

// Forces reports whether a timed-out GracefulRestart escalates to a forced
// restart.
func (e GracefulRestartEscalation) Forces() bool { return e == GracefulRestartEscalationForce }

// Default returns the compiled vm daemon configuration. These defaults are
// deliberately generous at the request boundary while retaining bounded,
// phase-specific failure detection.
func Default() VMDConfig {
	return VMDConfig{
		SnapshotMigrationBandwidthMiB: 1024,
		SnapshotCaptureWorkers:        2,
		Compression:                   compress.Default(),
		LogLevel:                      logging.LevelInfo,
		RequestTimeout:                24 * time.Hour,
		ActionTimeout:                 12 * time.Hour,
		ReconciliationTimeout:         30 * time.Second,
		StartupReconciliationTimeout:  30 * time.Second,
		ImageValidationTimeout:        2 * time.Hour,
		ImageBuildTimeout:             12 * time.Hour,
		ImagePackTimeout:              2 * time.Hour,
		ImageUnpackTimeout:            2 * time.Hour,
		ImagePullTimeout:              2 * time.Hour,
		ImagePushTimeout:              2 * time.Hour,
		DiskCloneTimeout:              30 * time.Minute,
		RuntimeLaunchTimeout:          5 * time.Minute,
		GracefulShutdownTimeout:       5 * time.Minute,
		ForcedShutdownTimeout:         30 * time.Second,
		RuntimeControlTimeout:         2 * time.Minute,
		RuntimeObservationTimeout:     30 * time.Second,
		NetworkOperationTimeout:       2 * time.Minute,
		NetworkNamespaceStopTimeout:   5 * time.Second,
		DatabaseLockTimeout:           5 * time.Second,
		PublicationTimeout:            30 * time.Second,
		PowerRequestTimeout:           5 * time.Minute,
		CleanupTimeout:                2 * time.Minute,
		FinalizationTimeout:           30 * time.Second,
	}
}

// Validate rejects incomplete snapshots and budgets that escape their owning
// action or request ceiling.
func (c VMDConfig) Validate() error {

	if !c.LogLevel.Valid() {
		return &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration is invalid",
			Fields: []diagnostic.Field{
				{Label: "setting", Value: "log_level"},
				{Label: "received value", Value: string(c.LogLevel)},
				{Label: "expected", Value: "debug, info, warn, or error"},
			},
		}
	}
	if c.DefaultImageRegistry != "" {
		if _, err := registryhost.Parse(c.DefaultImageRegistry); err != nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration is invalid",
				Fields: []diagnostic.Field{
					{Label: "setting", Value: "default_image_registry"},
					{Label: "problem", Value: err.Error()},
				},
				Hint:  "use an explicit registry host such as registry.example.com, or remove the setting",
				Cause: err,
			}
		}
	}
	if !c.GracefulRestartEscalation.Valid() {
		return &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration is invalid",
			Fields: []diagnostic.Field{
				{Label: "setting", Value: "graceful_restart_escalation"},
				{Label: "received value", Value: string(c.GracefulRestartEscalation)},
				{Label: "expected", Value: "none or force"},
			},
		}
	}
	values := []timeoutValue{
		{name: "request_timeout", duration: c.RequestTimeout},
		{name: "action_timeout", duration: c.ActionTimeout},
		{name: "reconciliation_timeout", duration: c.ReconciliationTimeout},
		{name: "startup_reconciliation_timeout", duration: c.StartupReconciliationTimeout},
		{name: "image_validation_timeout", duration: c.ImageValidationTimeout},
		{name: "image_build_timeout", duration: c.ImageBuildTimeout},
		{name: "image_pack_timeout", duration: c.ImagePackTimeout},
		{name: "image_unpack_timeout", duration: c.ImageUnpackTimeout},
		{name: "image_pull_timeout", duration: c.ImagePullTimeout},
		{name: "image_push_timeout", duration: c.ImagePushTimeout},
		{name: "disk_clone_timeout", duration: c.DiskCloneTimeout},
		{name: "runtime_launch_timeout", duration: c.RuntimeLaunchTimeout},
		{name: "graceful_shutdown_timeout", duration: c.GracefulShutdownTimeout},
		{name: "forced_shutdown_timeout", duration: c.ForcedShutdownTimeout},
		{name: "runtime_control_timeout", duration: c.RuntimeControlTimeout},
		{name: "runtime_observation_timeout", duration: c.RuntimeObservationTimeout},
		{name: "network_operation_timeout", duration: c.NetworkOperationTimeout},
		{name: "network_namespace_stop_timeout", duration: c.NetworkNamespaceStopTimeout},
		{name: "database_lock_timeout", duration: c.DatabaseLockTimeout},
		{name: "publication_timeout", duration: c.PublicationTimeout},
		{name: "power_request_timeout", duration: c.PowerRequestTimeout},
		{name: "cleanup_timeout", duration: c.CleanupTimeout},
		{name: "finalization_timeout", duration: c.FinalizationTimeout},
	}
	for _, value := range values {
		if value.duration <= 0 {
			return invalidTimeout(value, "a duration greater than zero")
		}
	}
	if c.ActionTimeout > c.RequestTimeout {
		return invalidTimeout(timeoutValue{name: "action_timeout", duration: c.ActionTimeout}, "no greater than request_timeout ("+c.RequestTimeout.String()+")")
	}
	for _, value := range values[2:] {
		if value.duration > c.ActionTimeout {
			return invalidTimeout(value, "no greater than action_timeout ("+c.ActionTimeout.String()+")")
		}
	}
	if err := ValidateSnapshotMigrationBandwidthMiB(c.SnapshotMigrationBandwidthMiB); err != nil {
		return err
	}
	if c.SnapshotCaptureWorkers < 1 || c.SnapshotCaptureWorkers > 8 {
		return &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration is invalid",
			Fields: []diagnostic.Field{
				{Label: "setting", Value: "snapshot_capture_workers"},
				{Label: "received value", Value: strconv.Itoa(c.SnapshotCaptureWorkers)},
				{Label: "expected", Value: "an integer between 1 and 8"},
			},
		}
	}
	return c.Compression.Validate()
}

type timeoutValue struct {
	name     string
	duration time.Duration
}

func invalidTimeout(value timeoutValue, expected string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration is invalid",
		Fields: []diagnostic.Field{
			{Label: "setting", Value: value.name},
			{Label: "received timeout", Value: value.duration.String()},
			{Label: "expected", Value: expected},
		},
	}
}

// ValidateSnapshotMigrationBandwidthMiB bounds conversion to QEMU's byte rate.
func ValidateSnapshotMigrationBandwidthMiB(value int64) error {
	if value > 0 && value <= math.MaxInt64>>20 {
		return nil
	}
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vm daemon configuration is invalid", Fields: []diagnostic.Field{
		{Label: "setting", Value: "snapshot_migration_bandwidth_mib"},
		{Label: "received value", Value: strconv.FormatInt(value, 10)},
		{Label: "expected", Value: "an integer between 1 and 8796093022207 MiB/s"},
	}}
}
