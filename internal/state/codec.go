// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/nvidia-dev/vmctl/internal/acceleration"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

type sqlRunner interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const machineColumns = `id, name, image, backing_image_id, backing_image_hash, disk_path, arch, machine_type,
cpu_model, smbios_manufacturer, smbios_product, smbios_serial, nic_model, firmware, cpus, memory_mib, allow_egress, boot_once_network,
pending_boot_once_network, vsock_cid, ssh_user, state, created_at, stack,
config_drive_path, max_nic_slots`

var errInvalidStateRow = errors.New("invalid saved state row")

func stateDecodeError(cause error) error {
	return fmt.Errorf("%w: %w", errInvalidStateRow, cause)
}

func listMachines(ctx context.Context, r sqlRunner) ([]domain.Machine, error) {
	return queryMachines(ctx, r, `SELECT `+machineColumns+` FROM machines ORDER BY created_at, id`)
}

func queryMachines(ctx context.Context, r sqlRunner, query string, args ...any) ([]domain.Machine, error) {
	rows, err := r.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query machines: %w", err)
	}
	var machines []domain.Machine
	for rows.Next() {
		machine, err := scanMachine(rows)
		if err != nil {
			return nil, closeRows(err, rows)
		}
		machines = append(machines, machine)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close machine rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read machines: %w", err)
	}
	for index := range machines {
		if err := hydrateMachine(ctx, r, &machines[index]); err != nil {
			return nil, err
		}
	}
	return machines, nil
}

type scanner interface{ Scan(...any) error }

func scanMachine(row scanner) (domain.Machine, error) {
	var machine domain.Machine
	var backingImageID sql.NullString
	var allowEgress, bootOnce, pendingBootOnce int
	var state, createdAt string
	err := row.Scan(
		&machine.ID, &machine.Name, &machine.Image, &backingImageID, &machine.BackingImageHash,
		&machine.DiskPath, &machine.Arch,
		&machine.MachineType, &machine.CPUModel, &machine.SMBIOSManufacturer, &machine.SMBIOSProduct, &machine.SMBIOSSerial, &machine.NICModel,
		&machine.Firmware, &machine.CPUs, &machine.MemoryMiB,
		&allowEgress, &bootOnce, &pendingBootOnce, &machine.VsockCID,
		&machine.SSHUser, &state, &createdAt, &machine.Stack,
		&machine.ConfigDrivePath, &machine.MaxNICSlots,
	)
	if err != nil {
		return machine, stateDecodeError(fmt.Errorf("decode machine row: %w", err))
	}
	if backingImageID.Valid {
		machine.BackingImageID = backingImageID.String
	}
	machine.AllowEgress = allowEgress != 0
	machine.BootOnceNetwork = bootOnce != 0
	machine.PendingBootOnceNetwork = pendingBootOnce != 0
	machine.State = domain.MachineState(state)
	machine.CreatedAt, err = parseTime(createdAt)
	if err != nil {
		return machine, stateDecodeError(fmt.Errorf("decode machine %q creation time: %w", machine.Name, err))
	}
	return machine, nil
}

func hydrateMachine(ctx context.Context, r sqlRunner, machine *domain.Machine) error {
	environmentRows, err := r.QueryContext(ctx, `SELECT name, value
FROM machine_environment WHERE machine_id = ? ORDER BY name`, machine.ID)
	if err != nil {
		return fmt.Errorf("load environment for machine %q: %w", machine.Name, err)
	}
	for environmentRows.Next() {
		var name, value string
		if err := environmentRows.Scan(&name, &value); err != nil {
			primary := stateDecodeError(fmt.Errorf("decode environment for machine %q: %w", machine.Name, err))
			return closeRows(primary, environmentRows)
		}
		if machine.Env == nil {
			machine.Env = make(map[string]string)
		}
		machine.Env[name] = value
	}
	if err := environmentRows.Close(); err != nil {
		return fmt.Errorf("close environment for machine %q: %w", machine.Name, err)
	}
	if err := environmentRows.Err(); err != nil {
		return fmt.Errorf("read environment for machine %q: %w", machine.Name, err)
	}
	publicationRows, err := r.QueryContext(ctx, `SELECT listen_address, host_port, guest_port, protocol
FROM machine_port_publications WHERE machine_id = ? ORDER BY protocol, host_port`, machine.ID)
	if err != nil {
		return fmt.Errorf("load port publications for machine %q: %w", machine.Name, err)
	}
	for publicationRows.Next() {
		var publication domain.PortPublication
		if err := publicationRows.Scan(&publication.ListenAddress, &publication.HostPort, &publication.GuestPort, &publication.Protocol); err != nil {
			primary := stateDecodeError(fmt.Errorf("decode port publication for machine %q: %w", machine.Name, err))
			return closeRows(primary, publicationRows)
		}
		machine.Publications = append(machine.Publications, publication)
	}
	if err := publicationRows.Close(); err != nil {
		return fmt.Errorf("close port publications for machine %q: %w", machine.Name, err)
	}
	if err := publicationRows.Err(); err != nil {
		return fmt.Errorf("read port publications for machine %q: %w", machine.Name, err)
	}
	nicRows, err := r.QueryContext(ctx, `SELECT attachment_id, slot, network_id, network_name, mac, ip
FROM machine_nics WHERE machine_id = ? ORDER BY ordinal`, machine.ID)
	if err != nil {
		return fmt.Errorf("load NICs for machine %q: %w", machine.Name, err)
	}
	for nicRows.Next() {
		var nic domain.MachineNIC
		if err := nicRows.Scan(&nic.AttachmentID, &nic.Slot, &nic.NetworkID, &nic.NetworkName, &nic.MAC, &nic.IP); err != nil {
			primary := stateDecodeError(fmt.Errorf("decode NIC for machine %q: %w", machine.Name, err))
			return closeRows(primary, nicRows)
		}
		machine.NICs = append(machine.NICs, nic)
	}
	if err := nicRows.Close(); err != nil {
		return fmt.Errorf("close NICs for machine %q: %w", machine.Name, err)
	}
	if err := nicRows.Err(); err != nil {
		return fmt.Errorf("read NICs for machine %q: %w", machine.Name, err)
	}
	volumeRows, err := r.QueryContext(ctx, `SELECT v.id, v.name, v.path, a.read_only
FROM machine_volume_attachments a
JOIN volumes v ON v.id = a.volume_id
WHERE a.machine_id = ? ORDER BY a.ordinal`, machine.ID)
	if err != nil {
		return fmt.Errorf("load volumes for machine %q: %w", machine.Name, err)
	}
	for volumeRows.Next() {
		var attachment domain.VolumeAttachment
		var readOnly int
		if err := volumeRows.Scan(&attachment.VolumeID, &attachment.Name, &attachment.Path, &readOnly); err != nil {
			primary := stateDecodeError(fmt.Errorf("decode volume for machine %q: %w", machine.Name, err))
			return closeRows(primary, volumeRows)
		}
		attachment.ReadOnly = readOnly != 0
		machine.Volumes = append(machine.Volumes, attachment)
	}
	if err := volumeRows.Close(); err != nil {
		return fmt.Errorf("close volumes for machine %q: %w", machine.Name, err)
	}
	if err := volumeRows.Err(); err != nil {
		return fmt.Errorf("read volumes for machine %q: %w", machine.Name, err)
	}
	var runtime domain.Runtime
	var runtimeAccelerator sql.NullString
	var runtimeStartedAt string
	err = r.QueryRowContext(ctx, `SELECT generation, phase, pid_file, pid, process_start_time, host_boot_id, qmp_path, log_path, boot_id,
	guest_agent_path, serial_path, namespace_pid, network_topology_version, max_nic_slots, accelerator, started_at FROM machine_runtimes WHERE machine_id = ?`, machine.ID).Scan(
		&runtime.Generation, &runtime.Phase,
		&runtime.PIDFile, &runtime.PID, &runtime.ProcessStartTime, &runtime.HostBootID,
		&runtime.QMPPath, &runtime.LogPath, &runtime.BootID,
		&runtime.GuestAgentPath, &runtime.SerialPath, &runtime.NamespacePID,
		&runtime.NetworkTopologyVersion, &runtime.MaxNICSlots, &runtimeAccelerator, &runtimeStartedAt,
	)
	if err == nil {
		runtime.Accelerator, err = decodeAccelerator(runtimeAccelerator)
		if err != nil {
			return stateDecodeError(fmt.Errorf("decode runtime accelerator for machine %q: %w", machine.Name, err))
		}
		if runtimeStartedAt != "" {
			runtime.StartedAt, err = parseTime(runtimeStartedAt)
			if err != nil {
				return stateDecodeError(fmt.Errorf("decode runtime start time for machine %q: %w", machine.Name, err))
			}
		}
		runtimeRows, rowsErr := r.QueryContext(ctx, `SELECT attachment_id, slot, network_id, tap, namespace_pid, device_id, netdev_id, phase
FROM machine_runtime_nics WHERE machine_id = ? ORDER BY ordinal`, machine.ID)
		if rowsErr != nil {
			return fmt.Errorf("load runtime NICs for machine %q: %w", machine.Name, rowsErr)
		}
		for runtimeRows.Next() {
			var nic domain.RuntimeNIC
			if scanErr := runtimeRows.Scan(&nic.AttachmentID, &nic.Slot, &nic.NetworkID, &nic.Tap, &nic.NamespacePID, &nic.DeviceID, &nic.NetdevID, &nic.Phase); scanErr != nil {
				primary := stateDecodeError(fmt.Errorf("decode runtime NIC for machine %q: %w", machine.Name, scanErr))
				return closeRows(primary, runtimeRows)
			}
			runtime.NICs = append(runtime.NICs, nic)
		}
		if closeErr := runtimeRows.Close(); closeErr != nil {
			return fmt.Errorf("close runtime NICs for machine %q: %w", machine.Name, closeErr)
		}
		if rowsErr := runtimeRows.Err(); rowsErr != nil {
			return fmt.Errorf("read runtime NICs for machine %q: %w", machine.Name, rowsErr)
		}
		machine.Runtime = &runtime
	} else if err != sql.ErrNoRows {
		return fmt.Errorf("load runtime for machine %q: %w", machine.Name, err)
	}

	var restartForce int
	var restartAccelerator string
	err = r.QueryRowContext(ctx, `SELECT force, accelerator FROM machine_restarts WHERE machine_id = ?`, machine.ID).Scan(
		&restartForce, &restartAccelerator,
	)
	if err == nil {
		accelerator, decodeErr := acceleration.Parse(restartAccelerator)
		if decodeErr != nil {
			return stateDecodeError(fmt.Errorf("decode restart accelerator for machine %q: %w", machine.Name, decodeErr))
		}
		machine.Restart = &domain.MachineRestart{Force: restartForce != 0, Accelerator: accelerator}
	} else if err != sql.ErrNoRows {
		return fmt.Errorf("load restart intent for machine %q: %w", machine.Name, err)
	}

	var imageProbes, override, probes sql.NullString
	err = r.QueryRowContext(ctx, `SELECT image_probes_json, probe_override_json, probes_json
FROM machine_probe_configs WHERE machine_id = ?`, machine.ID).Scan(&imageProbes, &override, &probes)
	if err == nil {
		if err := decodeOptionalJSON(imageProbes, &machine.ImageProbes); err != nil {
			return stateDecodeError(fmt.Errorf("decode image probes for machine %q: %w", machine.Name, err))
		}
		if err := decodeOptionalJSON(override, &machine.ProbeOverride); err != nil {
			return stateDecodeError(fmt.Errorf("decode probe override for machine %q: %w", machine.Name, err))
		}
		if err := decodeOptionalJSON(probes, &machine.Probes); err != nil {
			return stateDecodeError(fmt.Errorf("decode effective probes for machine %q: %w", machine.Name, err))
		}
	} else if err != sql.ErrNoRows {
		return fmt.Errorf("load probes for machine %q: %w", machine.Name, err)
	}

	rows, err := r.QueryContext(ctx, `SELECT slot, kind, status, observed_at, boot_id, exit_code, detail
FROM machine_observations WHERE machine_id = ? ORDER BY slot`, machine.ID)
	if err != nil {
		return fmt.Errorf("load observations for machine %q: %w", machine.Name, err)
	}
	for rows.Next() {
		var slot, status, observedAt string
		var observation domain.ProbeObservation
		var exitCode sql.NullInt64
		if err := rows.Scan(&slot, &observation.Kind, &status, &observedAt, &observation.BootID, &exitCode, &observation.Detail); err != nil {
			primary := stateDecodeError(fmt.Errorf("decode observation for machine %q: %w", machine.Name, err))
			return closeRows(primary, rows)
		}
		observation.Status = domain.ProbeStatus(status)
		observation.ObservedAt, err = parseTime(observedAt)
		if err != nil {
			primary := stateDecodeError(fmt.Errorf("decode observation time for machine %q: %w", machine.Name, err))
			return closeRows(primary, rows)
		}
		if exitCode.Valid {
			value := int(exitCode.Int64)
			observation.ExitCode = &value
		}
		if machine.Runtime == nil || observation.BootID != machine.Runtime.BootID {
			continue
		}
		switch slot {
		case "readiness":
			machine.ReadinessObservation = &observation
		case "health":
			machine.HealthObservation = &observation
		}
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close observations for machine %q: %w", machine.Name, err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read observations for machine %q: %w", machine.Name, err)
	}
	return nil
}

func closeRows(primary error, rows *sql.Rows) error {
	return errors.Join(primary, rows.Close())
}

func insertMachine(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	_, err := r.ExecContext(ctx, `INSERT INTO machines (`+machineColumns+`) VALUES (
?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		machine.ID, machine.Name, machine.Image, nullString(machine.BackingImageID), machine.BackingImageHash,
		machine.DiskPath, machine.Arch,
		machine.MachineType, machine.CPUModel, machine.SMBIOSManufacturer, machine.SMBIOSProduct, machine.SMBIOSSerial, machine.NICModel,
		machine.Firmware, machine.CPUs, machine.MemoryMiB,
		boolInt(machine.AllowEgress), boolInt(machine.BootOnceNetwork), boolInt(machine.PendingBootOnceNetwork),
		machine.VsockCID, machine.SSHUser, string(machine.State), formatTime(machine.CreatedAt), machine.Stack,
		machine.ConfigDrivePath, machine.MaxNICSlots,
	)
	if err != nil {
		return err
	}
	return syncMachineChildren(ctx, r, machine)
}

func updateMachineRow(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	result, err := r.ExecContext(ctx, `UPDATE machines SET
name = ?, image = ?, backing_image_id = ?, backing_image_hash = ?, disk_path = ?,
arch = ?, machine_type = ?, cpu_model = ?, smbios_manufacturer = ?, smbios_product = ?, smbios_serial = ?, nic_model = ?, firmware = ?, cpus = ?,
memory_mib = ?, allow_egress = ?, boot_once_network = ?, pending_boot_once_network = ?, vsock_cid = ?,
ssh_user = ?, state = ?, created_at = ?,
stack = ?, config_drive_path = ?, max_nic_slots = ?
WHERE id = ?`,
		machine.Name, machine.Image, nullString(machine.BackingImageID), machine.BackingImageHash,
		machine.DiskPath, machine.Arch, machine.MachineType, machine.CPUModel, machine.SMBIOSManufacturer, machine.SMBIOSProduct, machine.SMBIOSSerial, machine.NICModel,
		machine.Firmware, machine.CPUs, machine.MemoryMiB,
		boolInt(machine.AllowEgress), boolInt(machine.BootOnceNetwork), boolInt(machine.PendingBootOnceNetwork), machine.VsockCID,
		machine.SSHUser, string(machine.State), formatTime(machine.CreatedAt), machine.Stack,
		machine.ConfigDrivePath, machine.MaxNICSlots, machine.ID,
	)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect machine update: %w", err)
	}
	if rows != 1 {
		return fmt.Errorf("machine update affected %d rows, want 1", rows)
	}
	return syncMachineChildren(ctx, r, machine)
}

func syncMachineChildren(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if err := syncMachineEnvironment(ctx, r, machine); err != nil {
		return err
	}
	if err := syncMachineNICs(ctx, r, machine); err != nil {
		return err
	}
	if err := syncMachineVolumes(ctx, r, machine); err != nil {
		return err
	}
	if err := syncMachinePublications(ctx, r, machine); err != nil {
		return err
	}
	if err := syncMachineRuntime(ctx, r, machine); err != nil {
		return err
	}
	if err := syncMachineRestart(ctx, r, machine); err != nil {
		return err
	}
	if err := syncMachineProbeConfig(ctx, r, machine); err != nil {
		return err
	}
	return syncMachineObservations(ctx, r, machine)
}

func syncMachineVolumes(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if _, err := r.ExecContext(ctx, `DELETE FROM machine_volume_attachments WHERE machine_id = ?`, machine.ID); err != nil {
		return err
	}
	for ordinal, attachment := range machine.Volumes {
		if attachment.VolumeID == "" {
			return fmt.Errorf("machine %q has a volume attachment without an ID", machine.Name)
		}
		var name, path, phase string
		if err := r.QueryRowContext(ctx, `SELECT name, path, phase FROM volumes WHERE id = ?`, attachment.VolumeID).Scan(&name, &path, &phase); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("machine %q volume %q: %w", machine.Name, attachment.VolumeID, identifier.ErrNotFound)
			}
			return fmt.Errorf("inspect volume for machine %q: %w", machine.Name, err)
		}
		if phase != string(domain.VolumeReady) {
			return fmt.Errorf("machine %q volume %q is not ready", machine.Name, name)
		}
		if attachment.Name != "" && attachment.Name != name || attachment.Path != "" && attachment.Path != path {
			return fmt.Errorf("machine %q volume %q metadata changed", machine.Name, name)
		}
		if _, err := r.ExecContext(ctx, `INSERT INTO machine_volume_attachments
(machine_id, volume_id, ordinal, read_only) VALUES (?, ?, ?, ?)`,
			machine.ID, attachment.VolumeID, ordinal, boolInt(attachment.ReadOnly)); err != nil {
			return fmt.Errorf("attach volume %q to machine %q: %w", name, machine.Name, err)
		}
	}
	return nil
}

func syncMachineRestart(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if machine.Restart == nil {
		_, err := r.ExecContext(ctx, `DELETE FROM machine_restarts WHERE machine_id = ?`, machine.ID)
		return err
	}
	accelerator, err := acceleration.Parse(string(machine.Restart.Accelerator))
	if err != nil {
		return stateDecodeError(fmt.Errorf("encode restart accelerator for machine %q: %w", machine.Name, err))
	}
	_, err = r.ExecContext(ctx, `INSERT INTO machine_restarts (machine_id, force, accelerator)
VALUES (?, ?, ?) ON CONFLICT(machine_id) DO UPDATE SET
force = excluded.force, accelerator = excluded.accelerator`, machine.ID, boolInt(machine.Restart.Force), accelerator)
	return err
}

func syncMachineEnvironment(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if _, err := r.ExecContext(ctx, `DELETE FROM machine_environment WHERE machine_id = ?`, machine.ID); err != nil {
		return err
	}
	for name, value := range machine.Env {
		if _, err := r.ExecContext(ctx, `INSERT INTO machine_environment (
machine_id, name, value) VALUES (?, ?, ?)`, machine.ID, name, value); err != nil {
			return err
		}
	}
	return nil
}

func syncMachineNICs(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if _, err := r.ExecContext(ctx, `DELETE FROM machine_nics WHERE machine_id = ?`, machine.ID); err != nil {
		return err
	}
	for ordinal, nic := range machine.NICs {
		if _, err := r.ExecContext(ctx, `INSERT INTO machine_nics (
machine_id, ordinal, attachment_id, slot, network_id, network_name, mac, ip) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			machine.ID, ordinal, nic.AttachmentID, nic.Slot, nic.NetworkID, nic.NetworkName, nic.MAC, nic.IP); err != nil {
			return err
		}
	}
	return nil
}

func syncMachinePublications(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if _, err := r.ExecContext(ctx, `DELETE FROM machine_port_publications WHERE machine_id = ?`, machine.ID); err != nil {
		return err
	}
	for _, publication := range machine.Publications {
		if _, err := r.ExecContext(ctx, `INSERT INTO machine_port_publications (
machine_id, listen_address, host_port, guest_port, protocol) VALUES (?, ?, ?, ?, ?)`,
			machine.ID, publication.ListenAddress, publication.HostPort, publication.GuestPort, publication.Protocol); err != nil {
			return err
		}
	}
	return nil
}

func syncMachineRuntime(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if machine.Runtime == nil {
		_, err := r.ExecContext(ctx, `DELETE FROM machine_runtimes WHERE machine_id = ?`, machine.ID)
		return err
	}
	runtime := machine.Runtime
	accelerator, err := acceleration.Parse(string(runtime.Accelerator))
	if err != nil {
		return stateDecodeError(fmt.Errorf("encode runtime accelerator for machine %q: %w", machine.Name, err))
	}
	if _, err := r.ExecContext(ctx, `INSERT INTO machine_runtimes (
	machine_id, generation, phase, pid_file, pid, process_start_time, host_boot_id, qmp_path, log_path, boot_id, guest_agent_path, serial_path, namespace_pid,
	network_topology_version, max_nic_slots, accelerator, started_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(machine_id) DO UPDATE SET
	generation = excluded.generation, phase = excluded.phase,
	pid_file = excluded.pid_file, pid = excluded.pid,
	process_start_time = excluded.process_start_time, host_boot_id = excluded.host_boot_id,
	qmp_path = excluded.qmp_path,
log_path = excluded.log_path, boot_id = excluded.boot_id,
	guest_agent_path = excluded.guest_agent_path, serial_path = excluded.serial_path,
namespace_pid = excluded.namespace_pid,
network_topology_version = excluded.network_topology_version,
		max_nic_slots = excluded.max_nic_slots,
		accelerator = excluded.accelerator,
		started_at = excluded.started_at`, machine.ID, runtime.Generation, runtime.Phase, runtime.PIDFile, runtime.PID, runtime.ProcessStartTime, runtime.HostBootID, runtime.QMPPath,
		runtime.LogPath, runtime.BootID, runtime.GuestAgentPath, runtime.SerialPath,
		runtime.NamespacePID, runtime.NetworkTopologyVersion, runtime.MaxNICSlots, accelerator, formatOptionalTime(runtime.StartedAt)); err != nil {
		return err
	}
	if _, err := r.ExecContext(ctx, `DELETE FROM machine_runtime_nics WHERE machine_id = ?`, machine.ID); err != nil {
		return err
	}
	for ordinal, nic := range runtime.NICs {
		if _, err := r.ExecContext(ctx, `INSERT INTO machine_runtime_nics (
machine_id, ordinal, attachment_id, slot, network_id, tap, namespace_pid, device_id, netdev_id, phase
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			machine.ID, ordinal, nic.AttachmentID, nic.Slot, nic.NetworkID, nic.Tap, nic.NamespacePID,
			nic.DeviceID, nic.NetdevID, nic.Phase); err != nil {
			return err
		}
	}
	return nil
}

func decodeAccelerator(value sql.NullString) (acceleration.Policy, error) {
	if !value.Valid {
		return acceleration.Auto, nil
	}
	return acceleration.Parse(value.String)
}

func syncMachineProbeConfig(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if machine.ImageProbes == nil && machine.ProbeOverride == nil && machine.Probes == nil {
		_, err := r.ExecContext(ctx, `DELETE FROM machine_probe_configs WHERE machine_id = ?`, machine.ID)
		return err
	}
	imageProbes, err := encodeOptionalJSON(machine.ImageProbes)
	if err != nil {
		return err
	}
	override, err := encodeOptionalJSON(machine.ProbeOverride)
	if err != nil {
		return err
	}
	probes, err := encodeOptionalJSON(machine.Probes)
	if err != nil {
		return err
	}
	_, err = r.ExecContext(ctx, `INSERT INTO machine_probe_configs (
machine_id, image_probes_json, probe_override_json, probes_json) VALUES (?, ?, ?, ?)
ON CONFLICT(machine_id) DO UPDATE SET
image_probes_json = excluded.image_probes_json,
probe_override_json = excluded.probe_override_json,
probes_json = excluded.probes_json`, machine.ID, imageProbes, override, probes)
	return err
}

func syncMachineObservations(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	observations := []struct {
		slot        string
		observation *domain.ProbeObservation
	}{
		{slot: "readiness", observation: machine.ReadinessObservation},
		{slot: "health", observation: machine.HealthObservation},
	}
	for _, entry := range observations {
		observation := entry.observation
		if observation == nil {
			if _, err := r.ExecContext(ctx, `DELETE FROM machine_observations WHERE machine_id = ? AND slot = ?`, machine.ID, entry.slot); err != nil {
				return err
			}
			continue
		}
		var exitCode any
		if observation.ExitCode != nil {
			exitCode = *observation.ExitCode
		}
		if _, err := r.ExecContext(ctx, `INSERT INTO machine_observations (
machine_id, slot, kind, status, observed_at, boot_id, exit_code, detail
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(machine_id, slot) DO UPDATE SET
kind = excluded.kind, status = excluded.status, observed_at = excluded.observed_at,
boot_id = excluded.boot_id, exit_code = excluded.exit_code, detail = excluded.detail`,
			machine.ID, entry.slot, observation.Kind, string(observation.Status),
			formatTime(observation.ObservedAt), observation.BootID, exitCode, observation.Detail); err != nil {
			return err
		}
	}
	return nil
}

func updateMachine(ctx context.Context, r sqlRunner, oldID string, machine domain.Machine) error {
	if machine.ID != oldID {
		return fmt.Errorf("%w: %q to %q", ErrMachineIDChanged, oldID, machine.ID)
	}
	return updateMachineRow(ctx, r, machine)
}

func listNetworks(ctx context.Context, r sqlRunner) ([]domain.Network, error) {
	rows, err := r.QueryContext(ctx, `SELECT id, name, bridge, mtu, namespace_pid, namespace_process_start_time, namespace_host_boot_id, created_at, stack
FROM networks ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("query networks: %w", err)
	}
	var networks []domain.Network
	for rows.Next() {
		var network domain.Network
		var createdAt string
		if err := rows.Scan(&network.ID, &network.Name, &network.Bridge, &network.MTU, &network.NamespacePID,
			&network.NamespaceProcessStartTime, &network.NamespaceHostBootID, &createdAt, &network.Stack); err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network row: %w", err)), rows)
		}
		network.CreatedAt, err = parseTime(createdAt)
		if err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network %q creation time: %w", network.Name, err)), rows)
		}
		networks = append(networks, network)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close network rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read networks: %w", err)
	}
	return networks, nil
}

func insertNetwork(ctx context.Context, r sqlRunner, network domain.Network) error {
	_, err := r.ExecContext(ctx, `INSERT INTO networks
	(id, name, bridge, mtu, namespace_pid, namespace_process_start_time, namespace_host_boot_id, created_at, stack) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, network.ID,
		network.Name, network.Bridge, network.MTU, network.NamespacePID, network.NamespaceProcessStartTime,
		network.NamespaceHostBootID, formatTime(network.CreatedAt), network.Stack)
	return err
}

func listNetworkExports(ctx context.Context, r sqlRunner) ([]domain.NetworkExport, error) {
	rows, err := r.QueryContext(ctx, `SELECT id, network_id, host_interface,
network_interface, host_mac, mtu, desired_state, operation_state, created_at, updated_at
FROM network_exports ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("query network exports: %w", err)
	}
	var exports []domain.NetworkExport
	for rows.Next() {
		var export domain.NetworkExport
		var desired, operation, createdAt, updatedAt string
		if err := rows.Scan(&export.ID, &export.NetworkID, &export.HostInterface,
			&export.NetworkInterface, &export.HostMAC, &export.MTU, &desired, &operation,
			&createdAt, &updatedAt); err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network export row: %w", err)), rows)
		}
		export.DesiredState = domain.ExportDesiredState(desired)
		export.OperationState = domain.ExportOperationState(operation)
		export.CreatedAt, err = parseTime(createdAt)
		if err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network export creation time: %w", err)), rows)
		}
		export.UpdatedAt, err = parseTime(updatedAt)
		if err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network export update time: %w", err)), rows)
		}
		exports = append(exports, export)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close network export rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read network exports: %w", err)
	}
	return exports, nil
}

func insertNetworkExport(ctx context.Context, r sqlRunner, export domain.NetworkExport) error {
	_, err := r.ExecContext(ctx, `INSERT INTO network_exports (
id, network_id, host_interface, network_interface, host_mac, mtu, desired_state,
operation_state, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		export.ID, export.NetworkID, export.HostInterface, export.NetworkInterface,
		export.HostMAC, export.MTU, string(export.DesiredState), string(export.OperationState),
		formatTime(export.CreatedAt), formatTime(export.UpdatedAt))
	return err
}

func listNetworkLinks(ctx context.Context, r sqlRunner) ([]domain.NetworkLink, error) {
	rows, err := r.QueryContext(ctx, `SELECT id, network_id, external_interface, bridge,
mtu, owner_stack, desired_state, operation_state, created_at, updated_at
FROM network_links ORDER BY created_at, id`)
	if err != nil {
		return nil, fmt.Errorf("query network links: %w", err)
	}
	var links []domain.NetworkLink
	for rows.Next() {
		var link domain.NetworkLink
		var desired, operation, createdAt, updatedAt string
		if err := rows.Scan(&link.ID, &link.NetworkID, &link.ExternalInterface,
			&link.Bridge, &link.MTU, &link.OwnerStack, &desired, &operation,
			&createdAt, &updatedAt); err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network link row: %w", err)), rows)
		}
		link.DesiredState = domain.NetworkLinkDesiredState(desired)
		link.OperationState = domain.NetworkLinkOperationState(operation)
		link.CreatedAt, err = parseTime(createdAt)
		if err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network link creation time: %w", err)), rows)
		}
		link.UpdatedAt, err = parseTime(updatedAt)
		if err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode network link update time: %w", err)), rows)
		}
		links = append(links, link)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close network link rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read network links: %w", err)
	}
	return links, nil
}

func insertNetworkLink(ctx context.Context, r sqlRunner, link domain.NetworkLink) error {
	_, err := r.ExecContext(ctx, `INSERT INTO network_links (
id, network_id, external_interface, bridge, mtu, owner_stack, desired_state,
operation_state, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		link.ID, link.NetworkID, link.ExternalInterface, link.Bridge, link.MTU,
		link.OwnerStack, string(link.DesiredState), string(link.OperationState),
		formatTime(link.CreatedAt), formatTime(link.UpdatedAt))
	return err
}

func listImages(ctx context.Context, r sqlRunner) ([]domain.Image, error) {
	rows, err := r.QueryContext(ctx, `SELECT v.id, v.name, v.version, a.hash,
a.disk_path, a.format, a.arch, a.cpu_model, a.cpus, a.memory_mib, a.boot_once_network, a.ssh_user,
	a.probes_json, a.size_bytes, a.content_digest, a.parent_hash, a.virtual_size_bytes,
	a.managed, a.identity_version, v.created_at,
CASE WHEN t.version_id = v.id THEN 1 ELSE 0 END
FROM image_versions v JOIN image_artifacts a ON a.hash = v.artifact_hash
LEFT JOIN image_tags t ON t.name = v.name
ORDER BY v.name, v.version`)
	if err != nil {
		return nil, fmt.Errorf("query images: %w", err)
	}
	var images []domain.Image
	for rows.Next() {
		var image domain.Image
		var bootOnce, managed, current int
		var probes, parentHash sql.NullString
		var createdAt string
		if err := rows.Scan(&image.ID, &image.Tag, &image.Version, &image.Hash, &image.DiskPath,
			&image.Format, &image.Arch, &image.CPUModel, &image.CPUs, &image.MemoryMiB, &bootOnce,
			&image.SSHUser, &probes, &image.SizeBytes, &image.ContentDigest, &parentHash,
			&image.VirtualSizeBytes, &managed,
			&image.IdentityVersion, &createdAt, &current); err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode image row: %w", err)), rows)
		}
		image.BootOnceNetwork = bootOnce != 0
		image.Managed = managed != 0
		image.ParentHash = parentHash.String
		image.Current = current != 0
		if err := decodeOptionalJSON(probes, &image.Probes); err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode probes for image %q: %w", image.Tag, err)), rows)
		}
		image.CreatedAt, err = parseTime(createdAt)
		if err != nil {
			return nil, closeRows(stateDecodeError(fmt.Errorf("decode image %q creation time: %w", image.Tag, err)), rows)
		}
		images = append(images, image)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close image rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read images: %w", err)
	}
	return images, nil
}

func insertImage(ctx context.Context, r sqlRunner, image domain.Image) error {
	if err := insertImageArtifact(ctx, r, image); err != nil {
		return err
	}
	probes, err := encodeOptionalJSON(image.Probes)
	if err != nil {
		return err
	}
	versionKey := image.ID
	_, err = r.ExecContext(ctx, `INSERT INTO image_versions (
id, name, version, hash, disk_path, format, arch, cpus, memory_mib, boot_once_network,
ssh_user, probes_json, size_bytes, content_digest, managed, created_at, artifact_hash
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, image.ID, image.Tag,
		image.Version, versionKey, image.DiskPath, image.Format, image.Arch, image.CPUs,
		image.MemoryMiB, boolInt(image.BootOnceNetwork), image.SSHUser, probes,
		image.SizeBytes, image.ContentDigest, boolInt(image.Managed), formatTime(image.CreatedAt), image.Hash)
	return err
}

func insertImageArtifact(ctx context.Context, r sqlRunner, image domain.Image) error {
	probes, err := encodeOptionalJSON(image.Probes)
	if err != nil {
		return err
	}
	if _, err = r.ExecContext(ctx, `INSERT INTO image_artifacts (
hash, disk_path, format, arch, cpu_model, cpus, memory_mib, boot_once_network, ssh_user,
	probes_json, size_bytes, content_digest, parent_hash, virtual_size_bytes,
	managed, identity_version
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(hash) DO NOTHING`,
		image.Hash, image.DiskPath, image.Format, image.Arch, image.CPUModel, image.CPUs, image.MemoryMiB,
		boolInt(image.BootOnceNetwork), image.SSHUser, probes, image.SizeBytes,
		image.ContentDigest, nullString(image.ParentHash), image.VirtualSizeBytes,
		boolInt(image.Managed), image.IdentityVersion); err != nil {
		return err
	}
	return nil
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func encodeOptionalJSON(value any) (any, error) {
	if value == nil || (reflect.ValueOf(value).Kind() == reflect.Pointer && reflect.ValueOf(value).IsNil()) {
		return nil, nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode nested state: %w", err)
	}
	return string(data), nil
}

func decodeOptionalJSON[T any](value sql.NullString, target **T) error {
	if !value.Valid {
		*target = nil
		return nil
	}
	var decoded T
	if err := json.Unmarshal([]byte(value.String), &decoded); err != nil {
		return err
	}
	*target = &decoded
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func formatTime(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) }

func formatOptionalTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return formatTime(value)
}

func parseTime(value string) (time.Time, error) { return time.Parse(time.RFC3339Nano, value) }
