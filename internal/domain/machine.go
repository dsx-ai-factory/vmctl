// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"fmt"
	"time"

	"github.com/nvidia-dev/vmctl/internal/acceleration"
)

type MachineState string

const (
	MachineStopped MachineState = "stopped"
	MachineRunning MachineState = "running"
	MachineFrozen  MachineState = "frozen"

	DefaultMaxNICSlots = 8
	MaximumMaxNICSlots = 16
)

type Machine struct {
	ID                     string              `json:"id"`
	Name                   string              `json:"name"`
	Image                  string              `json:"image"`
	BackingImageID         string              `json:"-"`
	BackingImageHash       string              `json:"image_hash,omitempty"`
	DiskPath               string              `json:"disk_path,omitempty"`
	Disk                   *MachineDisk        `json:"disk,omitempty"`
	ConfigDrivePath        string              `json:"config_drive_path,omitempty"`
	Arch                   string              `json:"arch"`
	MachineType            string              `json:"machine_type,omitempty"`
	CPUModel               string              `json:"cpu_model,omitempty"`
	SMBIOSManufacturer     string              `json:"smbios_manufacturer,omitempty"`
	SMBIOSProduct          string              `json:"smbios_product,omitempty"`
	SMBIOSSerial           string              `json:"smbios_serial,omitempty"`
	NICModel               string              `json:"nic_model,omitempty"`
	Firmware               string              `json:"firmware,omitempty"`
	FirmwareImage          string              `json:"firmware_image,omitempty"`
	FirmwareDigest         string              `json:"firmware_digest,omitempty"`
	CPUs                   int                 `json:"cpus"`
	HugetlbBacked          bool                `json:"hugetlb_backed,omitempty"`
	MemoryMiB              int                 `json:"memory_mib"`
	MaxNICSlots            int                 `json:"max_nic_slots"`
	NICs                   []MachineNIC        `json:"nics"`
	Devices                []DeviceAttachment  `json:"devices,omitempty"`
	Volumes                []VolumeAttachment  `json:"volumes,omitempty"`
	AllowEgress            bool                `json:"allow_egress,omitempty"`
	Publications           []PortPublication   `json:"publications,omitempty"`
	Env                    map[string]string   `json:"env,omitempty"`
	BootOnceNetwork        bool                `json:"boot_once_network,omitempty"`         // Immutable image preference; seeds a new machine's pending request.
	PendingBootOnceNetwork bool                `json:"pending_boot_once_network,omitempty"` // Consumable next-launch request, independent of image intent.
	PendingMediaBoot       *MediaBootSelection `json:"pending_media_boot,omitempty"`
	MediaBootAttempt       *MediaBootAttempt   `json:"media_boot_attempt,omitempty"`
	VsockCID               uint32              `json:"vsock_cid"`
	SSHUser                string              `json:"ssh_user"`
	ImageProbes            *ProbeRegistration  `json:"image_probes,omitempty"`
	ProbeOverride          *ProbeOverride      `json:"probe_override,omitempty"`
	Probes                 *ProbeRegistration  `json:"probes,omitempty"`
	ReadinessObservation   *ProbeObservation   `json:"readiness_observation,omitempty"`
	HealthObservation      *ProbeObservation   `json:"health_observation,omitempty"`
	State                  MachineState        `json:"state"`
	Runtime                *Runtime            `json:"runtime,omitempty"`
	Restart                *MachineRestart     `json:"-"`
	CreatedAt              time.Time           `json:"created_at"`
	Stack                  string              `json:"stack,omitempty"`
}

// MachineRestart is the durable intent for an in-progress restart. It remains
// persisted across the shutdown and replacement-launch legs so reconciliation
// never has to infer the user's requested outcome from process state alone.
// BootOnceNetwork belongs to this restart; PendingBootOnceNetwork may therefore
// accept an independent request for the following boot.
type MachineRestart struct {
	PowerOperationID string              `json:"power_operation_id,omitempty"`
	Force            bool                `json:"force"`
	Accelerator      acceleration.Policy `json:"accelerator"`
	BootOnceNetwork  bool                `json:"boot_once_network"`
	MediaBoot        *MediaBootSelection `json:"media_boot,omitempty"`
}

// MediaBootSelection identifies immutable content, independently of its guest
// slot or launch-time device index. It deliberately survives media ejection so
// an invalidated request fails at launch instead of booting a different device.
type MediaBootSelection struct {
	MediaID string `json:"media_id"`
	SHA256  string `json:"sha256"`
	BMCID   string `json:"bmc_id"`
}

// MediaBootAttempt is written before allowing guest execution. An uncertain
// attempt must never be replayed automatically: the daemon may have lost the
// acknowledgement of QMP cont. The BMC can explicitly select another attempt.
type MediaBootAttempt struct {
	Selection  MediaBootSelection `json:"selection"`
	Generation string             `json:"generation"`
	State      string             `json:"state"`
}

const (
	MediaBootUncertain = "uncertain"
	MediaBootStarted   = "started"
)

// MachineDisk is a fresh observation of one machine's writable disk. Allocated
// bytes cover only the machine-owned overlay, not shared backing-image layers.
type MachineDisk struct {
	AllocatedSizeBytes int64 `json:"allocated_size_bytes"`
	VirtualSizeBytes   int64 `json:"virtual_size_bytes"`
}

type PortPublication struct {
	ListenAddress string `json:"listen_address"`
	HostPort      int    `json:"host_port"`
	GuestPort     int    `json:"guest_port"`
	Protocol      string `json:"protocol"`
}

type Runtime struct {
	Generation             string              `json:"generation"`
	Phase                  RuntimePhase        `json:"phase"`
	Accelerator            acceleration.Policy `json:"accelerator,omitempty"`
	PIDFile                string              `json:"pid_file"`
	PID                    int                 `json:"pid,omitempty"`
	ProcessStartTime       uint64              `json:"process_start_time,omitempty"`
	HostBootID             string              `json:"host_boot_id,omitempty"`
	QMPPath                string              `json:"qmp_path"`
	LogPath                string              `json:"log_path"`
	NICs                   []RuntimeNIC        `json:"nics,omitempty"`
	BootID                 string              `json:"boot_id,omitempty"`
	GuestAgentPath         string              `json:"guest_agent_path,omitempty"`
	SerialPath             string              `json:"serial_path,omitempty"`
	NamespacePID           int                 `json:"namespace_pid,omitempty"`
	NetworkTopologyVersion int                 `json:"network_topology_version,omitempty"`
	MaxNICSlots            int                 `json:"max_nic_slots,omitempty"`
	StartedAt              time.Time           `json:"started_at,omitempty"`
}

type RuntimePhase string

const (
	RuntimePrepared  RuntimePhase = "prepared"
	RuntimeLaunching RuntimePhase = "launching"
	RuntimeRunning   RuntimePhase = "running"
	RuntimeCleaning  RuntimePhase = "cleaning"
	RuntimeOrphaned  RuntimePhase = "orphaned"

	LegacyRuntimeGeneration = "legacy"
)

type MachineNIC struct {
	NativeDevice string `json:"native_device,omitempty"`
	AttachmentID string `json:"attachment_id"`
	Slot         int    `json:"slot"`
	NetworkID    string `json:"network_id"`
	NetworkName  string `json:"network_name"`
	MAC          string `json:"mac"`
	IP           string `json:"ip,omitempty"`
}

// NormalizeMachineNICs upgrades registrations created before stable NIC slots
// existed and canonicalizes newly resolved machine definitions. A managed
// network can occur only once on a machine, so its durable network identity is
// also a stable attachment identity within that machine.
func NormalizeMachineNICs(machine *Machine) {
	if machine.MaxNICSlots == 0 {
		machine.MaxNICSlots = DefaultMaxNICSlots
		if GuestNICCount(machine.NICs) > machine.MaxNICSlots {
			machine.MaxNICSlots = GuestNICCount(machine.NICs)
		}
	}
	used := make(map[int]struct{}, len(machine.NICs))
	for index := range machine.NICs {
		nic := &machine.NICs[index]
		if nic.AttachmentID == "" {
			continue
		}
		used[nic.Slot] = struct{}{}
	}
	for index := range machine.NICs {
		nic := &machine.NICs[index]
		if nic.AttachmentID != "" {
			continue
		}
		nic.AttachmentID = nic.NetworkID
		if nic.AttachmentID == "" {
			nic.AttachmentID = nic.NetworkName
		}
		start := 0
		if nic.NativeDevice != "" {
			start = MaximumMaxNICSlots
		}
		for slot := start; ; slot++ {
			if _, exists := used[slot]; exists {
				continue
			}
			nic.Slot = slot
			used[slot] = struct{}{}
			break
		}
	}
	if machine.Runtime == nil {
		return
	}
	if machine.Runtime.Generation == "" {
		machine.Runtime.Generation = LegacyRuntimeGeneration
	}
	if machine.Runtime.Phase == "" {
		if machine.State == MachineStopped {
			machine.Runtime.Phase = RuntimeLaunching
		} else {
			machine.Runtime.Phase = RuntimeRunning
		}
	}
	byNetwork := make(map[string]MachineNIC, len(machine.NICs))
	for _, nic := range machine.NICs {
		byNetwork[nic.NetworkID] = nic
	}
	for index := range machine.Runtime.NICs {
		runtimeNIC := &machine.Runtime.NICs[index]
		desired, exists := byNetwork[runtimeNIC.NetworkID]
		if !exists {
			continue
		}
		if runtimeNIC.AttachmentID == "" {
			runtimeNIC.AttachmentID = desired.AttachmentID
			runtimeNIC.Slot = desired.Slot
		}
		if runtimeNIC.DeviceID == "" && desired.NativeDevice == "" {
			runtimeNIC.DeviceID = fmt.Sprintf("nic-device-%d", runtimeNIC.Slot)
		}
		if runtimeNIC.NetdevID == "" && desired.NativeDevice == "" {
			runtimeNIC.NetdevID = fmt.Sprintf("nic-netdev-%d", runtimeNIC.Slot)
		}
		if runtimeNIC.Phase == "" {
			runtimeNIC.Phase = RuntimeNICAttached
		}
	}
}

type RuntimeNIC struct {
	AttachmentID string          `json:"attachment_id"`
	Slot         int             `json:"slot"`
	NetworkID    string          `json:"network_id"`
	Tap          string          `json:"tap"`
	NamespacePID int             `json:"namespace_pid,omitempty"`
	DeviceID     string          `json:"device_id"`
	NetdevID     string          `json:"netdev_id"`
	Phase        RuntimeNICPhase `json:"phase"`
}

type RuntimeNICPhase string

const (
	RuntimeNICPrepared RuntimeNICPhase = "prepared"
	RuntimeNICAttached RuntimeNICPhase = "attached"
)

// GuestNICCount excludes native device uplinks, which consume no managed PCI NIC slot.
func GuestNICCount(nics []MachineNIC) int {
	count := 0
	for _, nic := range nics {
		if nic.NativeDevice == "" {
			count++
		}
	}
	return count
}
