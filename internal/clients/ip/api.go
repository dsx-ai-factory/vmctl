// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package ip isolates Linux network namespace and iproute2 behavior behind a
// semantic interface. Callers describe links and namespaces; only this package
// constructs ip, nsenter, or unshare command lines.
package ip

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

type Client interface {
	StartNamespace(context.Context, string) (int, error)
	StopNamespace(context.Context, int) error
	ObserveNamespace(int, string) (NamespaceObservation, error)
	EnsureBridge(context.Context, int, Bridge) error
	DeleteBridge(context.Context, int, string) error
	EnsureTap(context.Context, int, Tap) error
	DeleteTap(context.Context, int, string) error
	OpenTap(context.Context, int, string) (*os.File, error)
	ObserveExport(context.Context, int, Export) (ExportObservation, error)
	PublishExport(context.Context, int, Export) error
	HideExport(context.Context, string) error
	EnsureWireGuardLink(context.Context, int, WireGuardLink) error
	EnsureVXLAN(context.Context, int, VXLAN) error
	ObserveOverlay(context.Context, int, Overlay) (OverlayObservation, error)
	RemoveOwnedLink(context.Context, int, OwnedLink) error
}

type NamespaceObservation struct {
	Alive bool
	Owned bool
}

type Bridge struct {
	Name string
	MTU  int
}

type Tap struct {
	Name   string
	Bridge string
	MTU    int
}

type Export struct {
	HostInterface    string
	NetworkInterface string
	HostMAC          string
	Bridge           string
	Alias            string
	MTU              int
}

type ExportState string

const (
	ExportAbsent   ExportState = "absent"
	ExportPresent  ExportState = "present"
	ExportAttached ExportState = "attached"
	ExportPartial  ExportState = "partial"
	ExportConflict ExportState = "conflict"
)

func DescribeOperation(operation Operation) string {
	switch operation {
	case OperationStartNamespace:
		return "start network namespace anchor"
	case OperationStopNamespace:
		return "stop network namespace anchor"
	case OperationEnsureBridge:
		return "configure network bridge"
	case OperationDeleteBridge:
		return "delete network bridge"
	case OperationEnsureTap:
		return "configure TAP interface"
	case OperationDeleteTap:
		return "delete TAP interface"
	case OperationOpenTap:
		return "open TAP interface"
	case OperationPublishExport:
		return "publish network export"
	case OperationHideExport:
		return "delete network export"
	case OperationEnsureWGLink:
		return "configure WireGuard network link"
	case OperationEnsureVXLAN:
		return "configure VXLAN network link"
	case OperationRemoveLink:
		return "remove owned network link"
	default:
		return "perform network mutation"
	}
}

type ExportObservation struct {
	State             ExportState
	InspectionLimited bool
	Owned             bool
}

type WireGuardLink struct {
	Name    string
	Alias   string
	Address string
	MTU     int
}

type VXLAN struct {
	Name     string
	Alias    string
	Bridge   string
	Device   string
	LocalIP  string
	RemoteIP string
	VNI      int
	Port     int
	MTU      int
}

type Overlay struct {
	WireGuard WireGuardLink
	VXLAN     VXLAN
}

type OverlayState string

const (
	OverlayReady   OverlayState = "ready"
	OverlayPartial OverlayState = "partial"
)

type OverlayObservation struct {
	State  OverlayState
	Detail string
}

type OwnedLink struct {
	Name  string
	Alias string
}

type Operation string

const (
	OperationStartNamespace   Operation = "ip.start-namespace"
	OperationStopNamespace    Operation = "ip.stop-namespace"
	OperationObserveNamespace Operation = "ip.observe-namespace"
	OperationEnsureBridge     Operation = "ip.ensure-bridge"
	OperationDeleteBridge     Operation = "ip.delete-bridge"
	OperationEnsureTap        Operation = "ip.ensure-tap"
	OperationDeleteTap        Operation = "ip.delete-tap"
	OperationOpenTap          Operation = "ip.open-tap"
	OperationObserveExport    Operation = "ip.observe-export"
	OperationPublishExport    Operation = "ip.publish-export"
	OperationHideExport       Operation = "ip.hide-export"
	OperationEnsureWGLink     Operation = "ip.ensure-wireguard-link"
	OperationEnsureVXLAN      Operation = "ip.ensure-vxlan"
	OperationObserveOverlay   Operation = "ip.observe-overlay"
	OperationRemoveLink       Operation = "ip.remove-owned-link"
)

const (
	DescribeExportCreateVeth     = "create network export veth"
	DescribeExportEnterNamespace = "enter network export namespace"
	DescribeExportIdentifyHost   = "identify host network export"
	DescribeExportMovePeer       = "move network export peer"
	DescribeExportIdentifyPeer   = "identify network export peer"
	DescribeExportAttachPeer     = "attach network export peer"
	DescribeExportEnableHost     = "enable host network export"
	DescribeExportLeaveNamespace = "leave network export namespace"
	DescribeExportRollback       = "roll back network export veth"
)

var ErrNotInstalled = errors.New("required Linux networking tool is not installed")

type StartError struct {
	Executable string
	Missing    bool
	Policy     bool
	Cause      error
}

func (e *StartError) Error() string {
	return fmt.Sprintf("start network namespace with %s: %v", e.Executable, e.Cause)
}
func (e *StartError) Unwrap() error { return e.Cause }
func (e *StartError) Is(target error) bool {
	return target == ErrNotInstalled && e.Missing || errors.Is(e.Cause, target)
}

type Action struct {
	Sequence  int
	Operation Operation
	PID       int
	Owner     string
	Link      string
	At        time.Time
}
