// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/macaddr"
)

var (
	ErrNameExists       = errors.New("machine name already exists")
	ErrNetworkExists    = errors.New("network name already exists")
	ErrNetworkInUse     = errors.New("network is in use")
	ErrMachineRunning   = errors.New("machine must be stopped before it can be destroyed")
	ErrMachineIDChanged = errors.New("machine ID cannot be changed")
	ErrCIDExists        = errors.New("machine vsock CID already exists")
	ErrMACExists        = errors.New("machine MAC address already exists on network")
	ErrImageInUse       = errors.New("image is in use")
)

func placeholders(count int) string {
	if count < 1 {
		return "NULL"
	}
	result := "?"
	for index := 1; index < count; index++ {
		result += ", ?"
	}
	return result
}

func (s *Store) AddNetwork(ctx context.Context, network domain.Network) error {
	return s.write(ctx, "add network state", func(conn *sql.Conn) error {
		networks, err := listNetworks(ctx, conn)
		if err != nil {
			return err
		}
		for _, existing := range networks {
			if existing.Name == network.Name {
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "network name is already in use",
					Fields: []diagnostic.Field{
						{Label: "requested name", Value: network.Name},
						{Label: "existing network", Value: fmt.Sprintf("%s (%s)", existing.Name, shortReference(existing.ID))},
					},
					Hint: "choose a different network name", Cause: ErrNetworkExists,
				}
			}
		}
		if err := insertNetwork(ctx, conn, network); err != nil {
			return fmt.Errorf("add network %q: %w", network.Name, err)
		}
		return nil
	})
}

func (s *Store) EnsureDefaultNetwork(ctx context.Context, network domain.Network) (domain.Network, error) {
	var result domain.Network
	err := s.write(ctx, "ensure default network state", func(conn *sql.Conn) error {
		networks, err := listNetworks(ctx, conn)
		if err != nil {
			return err
		}
		for _, existing := range networks {
			if existing.Name == "default" {
				result = existing
				return nil
			}
		}
		if err := insertNetwork(ctx, conn, network); err != nil {
			return fmt.Errorf("add default network: %w", err)
		}
		result = network
		return nil
	})
	return result, err
}

func (s *Store) ListNetworks(ctx context.Context) ([]domain.Network, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.Network, error) { return listNetworks(ctx, r) })
}

func (s *Store) CompareAndSwapNetworkNamespacePID(ctx context.Context, id string, expected, desired int, identity ...domain.ProcessIdentity) (bool, error) {
	swapped := false
	process := domain.ProcessIdentity{PID: desired}
	if len(identity) != 0 {
		process = identity[0]
	}
	if desired == 0 {
		process = domain.ProcessIdentity{}
	}
	err := s.write(ctx, "compare and swap network namespace state", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE networks SET namespace_pid = ?, namespace_process_start_time = ?, namespace_host_boot_id = ? WHERE id = ? AND namespace_pid = ?`,
			desired, process.StartTime, process.HostBootID, id, expected)
		if err != nil {
			return fmt.Errorf("compare and swap network namespace: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect network namespace comparison: %w", err)
		}
		if rows == 1 {
			swapped = true
			return nil
		}
		if rows != 0 {
			return fmt.Errorf("compare and swap network namespace: updated %d rows", rows)
		}
		var exists int
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM networks WHERE id = ?)`, id).Scan(&exists); err != nil {
			return fmt.Errorf("inspect network namespace target: %w", err)
		}
		if exists == 0 {
			return identifier.ErrNotFound
		}
		return nil
	})
	return swapped, err
}

func (s *Store) ClearNetworkNamespacePID(ctx context.Context, id string, pid int) error {
	return s.write(ctx, "clear network namespace state", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE networks SET namespace_pid = 0, namespace_process_start_time = 0, namespace_host_boot_id = '' WHERE id = ? AND namespace_pid = ?`, id, pid)
		if err != nil {
			return fmt.Errorf("clear network namespace: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows == 0 {
			var exists int
			if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM networks WHERE id = ?`, id).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				return identifier.ErrNotFound
			}
		}
		return nil
	})
}

func (s *Store) CompareAndClearNetworkNamespaceIdentity(ctx context.Context, id string, identity domain.ProcessIdentity) (bool, error) {
	if !identity.Complete() {
		return false, errors.New("network namespace process identity is incomplete")
	}
	cleared := false
	err := s.write(ctx, "compare and clear network namespace state", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE networks
SET namespace_pid = 0, namespace_process_start_time = 0, namespace_host_boot_id = ''
WHERE id = ? AND namespace_pid = ? AND namespace_process_start_time = ? AND namespace_host_boot_id = ?`,
			id, identity.PID, identity.StartTime, identity.HostBootID)
		if err != nil {
			return fmt.Errorf("compare and clear network namespace: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect network namespace clear comparison: %w", err)
		}
		if rows == 1 {
			cleared = true
			return nil
		}
		if rows != 0 {
			return fmt.Errorf("compare and clear network namespace: updated %d rows", rows)
		}
		var exists int
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM networks WHERE id = ?)`, id).Scan(&exists); err != nil {
			return fmt.Errorf("inspect network namespace clear target: %w", err)
		}
		if exists == 0 {
			return identifier.ErrNotFound
		}
		return nil
	})
	return cleared, err
}

// CompareAndSwapMachineRuntimeIdentity backfills process identity only while
// the same incomplete acknowledged PID-file runtime remains saved.
func (s *Store) CompareAndSwapMachineRuntimeIdentity(ctx context.Context, id, generation, pidFile string, identity domain.ProcessIdentity) (bool, error) {
	swapped := false
	err := s.write(ctx, "compare and swap machine runtime process identity", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE machine_runtimes
SET pid = ?, process_start_time = ?, host_boot_id = ?
WHERE machine_id = ? AND generation = ? AND pid_file = ?
  AND (pid = 0 OR process_start_time = 0 OR host_boot_id = '')`, identity.PID, identity.StartTime, identity.HostBootID, id, generation, pidFile)
		if err != nil {
			return fmt.Errorf("compare and swap machine runtime process identity: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect machine runtime identity comparison: %w", err)
		}
		if rows > 1 {
			return fmt.Errorf("compare and swap machine runtime process identity: updated %d rows", rows)
		}
		swapped = rows == 1
		return nil
	})
	if err == nil {
		arguments := []any{"machine_id", id, "runtime_generation", generation, "pid_file", pidFile, "updated", swapped}
		arguments = append(arguments, logging.ProcessIdentity("saved", identity.PID, identity.StartTime, identity.HostBootID)...)
		logging.Debug(ctx, "machine runtime identity compare-and-swap committed", arguments...)
	}
	return swapped, err
}

func (s *Store) ResolveNetwork(ctx context.Context, target string) (domain.Network, error) {
	networks, err := s.ListNetworks(ctx)
	if err != nil {
		return domain.Network{}, err
	}
	candidate, err := resolveNetworkCandidate(target, networks)
	if err != nil {
		return domain.Network{}, resourceLookupError("network", target, "ID", "network list", err)
	}
	for _, network := range networks {
		if network.ID == candidate.ID {
			return network, nil
		}
	}
	return domain.Network{}, resourceLookupError("network", target, "ID", "network list", identifier.ErrNotFound)
}

func (s *Store) ListNetworkExports(ctx context.Context) ([]domain.NetworkExport, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.NetworkExport, error) { return listNetworkExports(ctx, r) })
}

func (s *Store) NetworkExport(ctx context.Context, networkID string) (domain.NetworkExport, error) {
	exports, err := s.ListNetworkExports(ctx)
	if err != nil {
		return domain.NetworkExport{}, err
	}
	for _, export := range exports {
		if export.NetworkID == networkID {
			return export, nil
		}
	}
	return domain.NetworkExport{}, identifier.ErrNotFound
}

func (s *Store) AddNetworkExport(ctx context.Context, export domain.NetworkExport) error {
	return s.write(ctx, "add network export state", func(conn *sql.Conn) error {
		if err := insertNetworkExport(ctx, conn, export); err != nil {
			return fmt.Errorf("add network export: %w", err)
		}
		return nil
	})
}

func (s *Store) UpdateNetworkExport(ctx context.Context, export domain.NetworkExport) error {
	return s.write(ctx, "update network export state", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE network_exports SET
host_interface = ?, network_interface = ?, host_mac = ?, mtu = ?, desired_state = ?,
operation_state = ?, updated_at = ? WHERE id = ?`, export.HostInterface,
			export.NetworkInterface, export.HostMAC, export.MTU, string(export.DesiredState),
			string(export.OperationState), formatTime(export.UpdatedAt), export.ID)
		if err != nil {
			return fmt.Errorf("update network export: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect network export update: %w", err)
		}
		if rows != 1 {
			return identifier.ErrNotFound
		}
		return nil
	})
}

func (s *Store) RemoveNetworkExport(ctx context.Context, id string) error {
	return s.write(ctx, "remove network export state", func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `DELETE FROM network_exports WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("remove network export: %w", err)
		}
		return nil
	})
}

func (s *Store) ListNetworkLinks(ctx context.Context) ([]domain.NetworkLink, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.NetworkLink, error) { return listNetworkLinks(ctx, r) })
}

func (s *Store) NetworkLink(ctx context.Context, networkID string) (domain.NetworkLink, error) {
	links, err := s.ListNetworkLinks(ctx)
	if err != nil {
		return domain.NetworkLink{}, err
	}
	for _, link := range links {
		if link.NetworkID == networkID || link.ID == networkID {
			return link, nil
		}
	}
	return domain.NetworkLink{}, identifier.ErrNotFound
}

func (s *Store) AddNetworkLink(ctx context.Context, link domain.NetworkLink) error {
	return s.write(ctx, "add network link state", func(conn *sql.Conn) error {
		if err := insertNetworkLink(ctx, conn, link); err != nil {
			return fmt.Errorf("add network link: %w", err)
		}
		return nil
	})
}

func (s *Store) UpdateNetworkLink(ctx context.Context, link domain.NetworkLink) error {
	return s.write(ctx, "update network link state", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE network_links SET
external_interface = ?, bridge = ?, mtu = ?, owner_stack = ?, desired_state = ?,
operation_state = ?, updated_at = ? WHERE id = ?`, link.ExternalInterface,
			link.Bridge, link.MTU, link.OwnerStack, string(link.DesiredState),
			string(link.OperationState), formatTime(link.UpdatedAt), link.ID)
		if err != nil {
			return fmt.Errorf("update network link: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect network link update: %w", err)
		}
		if rows != 1 {
			return identifier.ErrNotFound
		}
		return nil
	})
}

func (s *Store) RemoveNetworkLink(ctx context.Context, id string) error {
	return s.write(ctx, "remove network link state", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `DELETE FROM network_links WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("remove network link: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect network link removal: %w", err)
		}
		if rows != 1 {
			return identifier.ErrNotFound
		}
		return nil
	})
}

func (s *Store) RemoveNetwork(ctx context.Context, target string) (domain.Network, error) {
	return s.RemoveNetworkIf(ctx, target, nil)
}

// RemoveNetworkIf removes a network only when check still accepts the resolved
// snapshot inside the catalog write transaction.
func (s *Store) RemoveNetworkIf(ctx context.Context, target string, check func(domain.Network) error) (domain.Network, error) {
	var removed domain.Network
	err := s.write(ctx, "remove network state", func(conn *sql.Conn) error {
		networks, err := listNetworks(ctx, conn)
		if err != nil {
			return err
		}
		candidate, err := resolveNetworkCandidate(target, networks)
		if err != nil {
			return resourceLookupError("network", target, "ID", "network list", err)
		}
		for _, network := range networks {
			if network.ID != candidate.ID {
				continue
			}
			if check != nil {
				if err := check(network); err != nil {
					return err
				}
			}
			machines, err := listMachines(ctx, conn)
			if err != nil {
				return err
			}
			var attached []string
			for _, machine := range machines {
				usesNetwork := false
				for _, nic := range machine.NICs {
					if nic.NetworkID == network.ID || nic.NetworkName == network.Name {
						usesNetwork = true
						break
					}
				}
				if !usesNetwork && machine.Runtime != nil {
					for _, nic := range machine.Runtime.NICs {
						if nic.NetworkID == network.ID {
							usesNetwork = true
							break
						}
					}
				}
				if usesNetwork {
					attached = append(attached, fmt.Sprintf("%s  %s", shortReference(machine.ID), machine.Name))
				}
			}
			if len(attached) != 0 {
				sort.Strings(attached)
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while machines use it", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "attached machines", Lines: attached}}, Hint: "destroy the attached machines before deleting the network", Cause: ErrNetworkInUse}
			}
			var pairID string
			pairErr := conn.QueryRowContext(ctx, `SELECT p.id
FROM network_pairs p
LEFT JOIN network_pair_segments segment ON segment.pair_id = p.id
WHERE p.local_network_id = ? OR segment.network_id = ?
ORDER BY p.created_at, p.id LIMIT 1`, network.ID, network.ID).Scan(&pairID)
			if pairErr == nil {
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while it belongs to a pair",
					Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "network pair", Value: pairID}},
					Hint:   fmt.Sprintf("run 'sudo vm --state-dir %q network pair remove %s' first, then retry deletion", s.dir, pairID),
					Cause:  ErrNetworkInUse,
				}
			}
			if !errors.Is(pairErr, sql.ErrNoRows) {
				return fmt.Errorf("inspect network pair dependency: %w", pairErr)
			}
			links, err := listNetworkLinks(ctx, conn)
			if err != nil {
				return err
			}
			for _, link := range links {
				if link.NetworkID == network.ID {
					return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while it has a managed link", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "external interface", Value: link.ExternalInterface}}, Hint: fmt.Sprintf("run 'sudo vm --state-dir %q network link remove %s' first, then retry destruction", s.dir, network.Name), Cause: ErrNetworkInUse}
				}
			}
			exports, err := listNetworkExports(ctx, conn)
			if err != nil {
				return err
			}
			for _, export := range exports {
				if export.NetworkID == network.ID && (export.DesiredState == domain.ExportVisible || export.OperationState == domain.ExportApplying) {
					return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while it is exported", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}}, Hint: fmt.Sprintf("run 'sudo vm --state-dir %q network unexport %s' first, then retry destruction", s.dir, network.Name), Cause: ErrNetworkInUse}
				}
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM networks WHERE id = ?`, network.ID); err != nil {
				return fmt.Errorf("remove network %q: %w", network.Name, err)
			}
			removed = network
			return nil
		}
		return resourceLookupError("network", target, "ID", "network list", identifier.ErrNotFound)
	})
	return removed, err
}

func (s *Store) List(ctx context.Context) ([]domain.Machine, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.Machine, error) { return listMachines(ctx, r) })
}

func (s *Store) Add(ctx context.Context, machine domain.Machine) error {
	domain.NormalizeMachineNICs(&machine)
	err := s.write(ctx, "add machine state", func(conn *sql.Conn) error {
		if machine.Image != "" && machine.BackingImageID == "" {
			images, err := listImages(ctx, conn)
			if err != nil {
				return err
			}
			for _, image := range images {
				if image.Tag == machine.Image && image.Current {
					machine.BackingImageID = image.ID
					machine.BackingImageHash = image.Hash
					break
				}
			}
		}
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		if err := checkMachineConflicts(machine, machines, ""); err != nil {
			return err
		}
		if err := validateMachineVolumeReferences(ctx, conn, machine); err != nil {
			return err
		}
		if err := insertMachine(ctx, conn, machine); err != nil {
			return fmt.Errorf("add machine %q: %w", machine.Name, err)
		}
		return nil
	})
	if err == nil && machine.Runtime != nil {
		logMachineRuntimeTransition(ctx, "machine runtime state added", machine, runtimeLogState{}, runtimeLogStateOf(machine.Runtime))
	}
	return err
}

// ValidateMachineRegistration checks every catalog constraint that is knowable
// before machine storage is prepared. Add repeats the same check inside its
// write transaction so a concurrent registration cannot race this preflight.
func (s *Store) ValidateMachineRegistration(ctx context.Context, machine domain.Machine) error {
	domain.NormalizeMachineNICs(&machine)
	machines, err := s.List(ctx)
	if err != nil {
		return err
	}
	if err := checkMachineConflicts(machine, machines, ""); err != nil {
		return err
	}
	volumes, err := s.ListVolumes(ctx)
	if err != nil {
		return err
	}
	return validateMachineVolumeReferencesFromList(machine, volumes)
}

func validateMachineVolumeReferences(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	volumes, err := listVolumes(ctx, r)
	if err != nil {
		return err
	}
	return validateMachineVolumeReferencesFromList(machine, volumes)
}

func validateMachineVolumeReferencesFromList(machine domain.Machine, volumes []domain.Volume) error {
	byID := make(map[string]domain.Volume, len(volumes))
	for _, volume := range volumes {
		byID[volume.ID] = volume
	}
	for _, attachment := range machine.Volumes {
		volume, exists := byID[attachment.VolumeID]
		if !exists {
			return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "machine volume was not found", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "volume ID", Value: attachment.VolumeID}}, Hint: "create or restore the volume before creating the machine", Cause: identifier.ErrNotFound}
		}
		if volume.Phase != domain.VolumeReady {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine volume is not ready", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "volume", Value: volume.Name}, {Label: "volume state", Value: string(volume.Phase)}}, Hint: "finish the volume operation before creating the machine"}
		}
		if attachment.Name != "" && attachment.Name != volume.Name || attachment.Path != "" && attachment.Path != volume.Path {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine volume metadata changed", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "volume", Value: volume.Name}}, Hint: "resolve the volume again before creating the machine"}
		}
	}
	return nil
}

// ValidateMachineClone applies the source-state precondition enforced again by
// Clone's write transaction. Keeping the diagnostic here lets every command
// adapter use the same catalog contract.
func (*Store) ValidateMachineClone(machine domain.Machine) error {
	if machine.State == domain.MachineStopped {
		if machine.Runtime == nil {
			return nil
		}
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "machine cannot be cloned while runtime recovery is required",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}, {Label: "runtime phase", Value: string(machine.Runtime.Phase)}},
			Hint:   "inspect and reconcile the machine runtime before cloning", Cause: ErrMachineRunning,
		}
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine cannot be cloned",
		Fields: []diagnostic.Field{
			{Label: "machine", Value: machine.Name},
			{Label: "current state", Value: string(machine.State)},
			{Label: "required state", Value: "stopped"},
		},
		Hint: fmt.Sprintf("run 'vm stop %s' first", machine.Name), Cause: ErrMachineRunning,
	}
}

func (s *Store) Clone(ctx context.Context, target string, clone domain.Machine) (domain.Machine, error) {
	return s.CloneIf(ctx, target, clone, nil)
}

// CloneIf clones a source only when check still accepts the source snapshot
// inside the catalog write transaction. Application services use this to keep
// storage prepared from one definition from being registered against another.
func (s *Store) CloneIf(ctx context.Context, target string, clone domain.Machine, check func(domain.Machine) error) (domain.Machine, error) {
	var result domain.Machine
	err := s.write(ctx, "clone machine state", func(conn *sql.Conn) error {
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		candidate, err := identifier.Resolve(target, candidates(machines))
		if err != nil {
			return resourceLookupError("machine", target, "ID", "list", err)
		}
		if err := checkMachineConflicts(clone, machines, ""); err != nil {
			return err
		}
		for _, source := range machines {
			if source.ID != candidate.ID {
				continue
			}
			if err := s.ValidateMachineClone(source); err != nil {
				return err
			}
			if check != nil {
				if err := check(source); err != nil {
					return err
				}
			}
			result = source
			result.NICs = append([]domain.MachineNIC(nil), source.NICs...)
			result.Env = maps.Clone(source.Env)
			result.ID = clone.ID
			result.Name = clone.Name
			for index := range result.NICs {
				identity := result.NICs[index].NetworkID
				if identity == "" {
					identity = result.NICs[index].NetworkName
				}
				result.NICs[index].MAC = macaddr.ForAttachment(clone.ID, identity)
			}
			result.VsockCID = clone.VsockCID
			result.DiskPath = clone.DiskPath
			result.ConfigDrivePath = clone.ConfigDrivePath
			result.State = domain.MachineStopped
			result.Runtime = nil
			result.PendingBootOnceNetwork = false
			result.Publications = nil
			result.Volumes = nil
			result.ReadinessObservation = nil
			result.HealthObservation = nil
			result.CreatedAt = clone.CreatedAt
			if err := checkMachineConflicts(result, machines, ""); err != nil {
				return err
			}
			if err := insertMachine(ctx, conn, result); err != nil {
				return fmt.Errorf("clone machine %q: %w", clone.Name, err)
			}
			return nil
		}
		return identifier.ErrNotFound
	})
	return result, err
}

func (s *Store) Update(ctx context.Context, target string, update func(*domain.Machine) error) (domain.Machine, error) {
	var result domain.Machine
	var before runtimeLogState
	err := s.write(ctx, "update machine state", func(conn *sql.Conn) error {
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		candidate, err := identifier.Resolve(target, candidates(machines))
		if err != nil {
			return err
		}
		for _, machine := range machines {
			if machine.ID != candidate.ID {
				continue
			}
			oldID := machine.ID
			before = runtimeLogStateOf(machine.Runtime)
			if err := update(&machine); err != nil {
				return err
			}
			domain.NormalizeMachineNICs(&machine)
			if err := checkMachineConflicts(machine, machines, oldID); err != nil {
				return err
			}
			if err := updateMachine(ctx, conn, oldID, machine); err != nil {
				return fmt.Errorf("update machine %q: %w", machine.Name, err)
			}
			result = machine
			return nil
		}
		return identifier.ErrNotFound
	})
	if err == nil {
		after := runtimeLogStateOf(result.Runtime)
		if before != after {
			logMachineRuntimeTransition(ctx, "machine runtime state committed", result, before, after)
		}
	}
	return result, err
}

func (s *Store) Resolve(ctx context.Context, target string) (domain.Machine, error) {
	machines, err := s.List(ctx)
	if err != nil {
		return domain.Machine{}, err
	}
	candidate, err := identifier.Resolve(target, candidates(machines))
	if err != nil {
		return domain.Machine{}, resourceLookupError("machine", target, "ID", "list", err)
	}
	for _, machine := range machines {
		if machine.ID == candidate.ID {
			return machine, nil
		}
	}
	return domain.Machine{}, resourceLookupError("machine", target, "ID", "list", identifier.ErrNotFound)
}

func (s *Store) Remove(ctx context.Context, target string) (domain.Machine, error) {
	var removed domain.Machine
	err := s.write(ctx, "remove machine state", func(conn *sql.Conn) error {
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		candidate, err := identifier.Resolve(target, candidates(machines))
		if err != nil {
			return err
		}
		for _, machine := range machines {
			if machine.ID != candidate.ID {
				continue
			}
			if err := s.ValidateMachineRemoval(machine); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM machines WHERE id = ?`, machine.ID); err != nil {
				return fmt.Errorf("remove machine %q: %w", machine.Name, err)
			}
			removed = machine
			return nil
		}
		return resourceLookupError("machine", target, "ID", "list", identifier.ErrNotFound)
	})
	if err == nil && removed.Runtime != nil {
		logMachineRuntimeTransition(ctx, "machine runtime state removed", removed, runtimeLogStateOf(removed.Runtime), runtimeLogState{})
	}
	return removed, err
}

// ValidateMachineRemoval applies the persistence preconditions enforced again
// by Remove. Application services may use it to validate a planned post-cleanup
// snapshot without mutating the saved machine.
func (*Store) ValidateMachineRemoval(machine domain.Machine) error {
	if len(machine.Publications) != 0 {
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "machine cannot be destroyed while ports are published",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "published ports", Value: strconv.Itoa(len(machine.Publications))}},
			Hint:   fmt.Sprintf("use 'vm rm --force %s' to unpublish its ports and remove it", machine.Name),
		}
	}
	if machine.State != domain.MachineStopped {
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "machine cannot be destroyed",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required state", Value: "stopped"}},
			Hint:   fmt.Sprintf("run 'vm stop %s' first, or use 'vm rm --force %s'", machine.Name, machine.Name), Cause: ErrMachineRunning,
		}
	}
	if machine.Runtime != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "machine cannot be destroyed while runtime recovery is required",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}, {Label: "runtime phase", Value: string(machine.Runtime.Phase)}},
			Hint:   "inspect the machine runtime or use force destruction to terminate it first", Cause: ErrMachineRunning,
		}
	}
	return nil
}

// RuntimeSnapshot identifies the exact saved runtime generation inspected by a
// reconciliation pass.
type RuntimeSnapshot struct {
	Generation       string
	Phase            domain.RuntimePhase
	PIDFile          string
	PID              int
	ProcessStartTime uint64
	HostBootID       string
}

// PreparePendingRuntimeCleanup atomically claims an exact pending runtime for
// cleanup and records the observed process identity. The machine must still be
// stopped and the complete saved runtime snapshot must still match, so a
// runtime promoted by a concurrent lifecycle operation cannot be terminated
// from an older reconciliation observation.
func (s *Store) PreparePendingRuntimeCleanup(ctx context.Context, id string, expected RuntimeSnapshot, identity domain.ProcessIdentity) (bool, error) {
	prepared := false
	err := s.write(ctx, "prepare pending machine runtime cleanup", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `UPDATE machine_runtimes
SET phase = 'cleaning', pid = ?, process_start_time = ?, host_boot_id = ?
WHERE machine_id = ? AND generation = ? AND phase = ? AND pid_file = ?
  AND pid = ? AND process_start_time = ? AND host_boot_id = ?
  AND EXISTS (SELECT 1 FROM machines WHERE id = machine_runtimes.machine_id AND state = 'stopped')`,
			identity.PID, identity.StartTime, identity.HostBootID,
			id, expected.Generation, string(expected.Phase), expected.PIDFile,
			expected.PID, expected.ProcessStartTime, expected.HostBootID)
		if err != nil {
			return fmt.Errorf("prepare pending machine runtime cleanup: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect pending machine runtime cleanup comparison: %w", err)
		}
		if rows > 1 {
			return fmt.Errorf("prepare pending machine runtime cleanup: updated %d rows", rows)
		}
		prepared = rows == 1
		if prepared {
			return nil
		}
		var exists int
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM machines WHERE id = ?)`, id).Scan(&exists); err != nil {
			return fmt.Errorf("inspect pending machine runtime cleanup target: %w", err)
		}
		if exists == 0 {
			return identifier.ErrNotFound
		}
		return nil
	})
	if err == nil {
		arguments := []any{
			"machine_id", id, "runtime_generation", expected.Generation,
			"runtime_phase", expected.Phase, "pid_file", expected.PIDFile, "updated", prepared,
		}
		arguments = append(arguments, logging.ProcessIdentity("observed", identity.PID, identity.StartTime, identity.HostBootID)...)
		logging.Debug(ctx, "pending machine runtime cleanup compare-and-swap committed", arguments...)
	}
	return prepared, err
}

// ReconcileRuntimes atomically clears active or pending runtime records that
// still match a stale snapshot inspected by the caller. Matching the full
// process identity prevents an older reconciliation pass from stopping a
// machine that has since restarted. A pending runtime already belongs to a
// stopped machine, so only its runtime and observations need removal.
func (s *Store) ReconcileRuntimes(ctx context.Context, stale map[string]RuntimeSnapshot) ([]domain.Machine, error) {
	var reconciled []domain.Machine
	err := s.write(ctx, "reconcile machine runtime state", func(conn *sql.Conn) error {
		machines, err := listMachines(ctx, conn)
		if err != nil {
			return err
		}
		for _, machine := range machines {
			snapshot, ok := stale[machine.ID]
			if !ok || machine.Runtime == nil ||
				machine.Runtime.Generation != snapshot.Generation || machine.Runtime.Phase != snapshot.Phase ||
				machine.Runtime.PIDFile != snapshot.PIDFile || machine.Runtime.PID != snapshot.PID ||
				machine.Runtime.ProcessStartTime != snapshot.ProcessStartTime || machine.Runtime.HostBootID != snapshot.HostBootID {
				continue
			}
			reconciled = append(reconciled, machine)
			changed := int64(1)
			if machine.State != domain.MachineStopped {
				result, err := conn.ExecContext(ctx, `UPDATE machines SET state = 'stopped'
WHERE id = ? AND state != 'stopped' AND EXISTS (
    SELECT 1 FROM machine_runtimes
	WHERE machine_id = machines.id AND generation = ? AND phase = ? AND pid_file = ? AND pid = ?
      AND process_start_time = ? AND host_boot_id = ?
				)`, machine.ID, snapshot.Generation, string(snapshot.Phase), snapshot.PIDFile, snapshot.PID, snapshot.ProcessStartTime, snapshot.HostBootID)
				if err != nil {
					return fmt.Errorf("reconcile machine %q: %w", machine.Name, err)
				}
				changed, err = result.RowsAffected()
				if err != nil {
					return fmt.Errorf("reconcile machine %q: %w", machine.Name, err)
				}
			}
			if changed == 0 {
				reconciled = reconciled[:len(reconciled)-1]
				continue
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM machine_runtimes WHERE machine_id = ?`, machine.ID); err != nil {
				return fmt.Errorf("clear runtime for machine %q: %w", machine.Name, err)
			}
			if _, err := conn.ExecContext(ctx, `DELETE FROM machine_observations WHERE machine_id = ?`, machine.ID); err != nil {
				return fmt.Errorf("clear observations for machine %q: %w", machine.Name, err)
			}
		}
		return nil
	})
	if err == nil {
		for _, machine := range reconciled {
			logMachineRuntimeTransition(ctx, "stale machine runtime state cleared", machine, runtimeLogStateOf(machine.Runtime), runtimeLogState{})
		}
	}
	return reconciled, err
}

type runtimeLogState struct {
	Present          bool
	Generation       string
	Phase            domain.RuntimePhase
	PIDFile          string
	PID              int
	ProcessStartTime uint64
	HostBootID       string
}

func runtimeLogStateOf(runtime *domain.Runtime) runtimeLogState {
	if runtime == nil {
		return runtimeLogState{}
	}
	return runtimeLogState{
		Present: true, Generation: runtime.Generation, Phase: runtime.Phase, PIDFile: runtime.PIDFile, PID: runtime.PID,
		ProcessStartTime: runtime.ProcessStartTime, HostBootID: runtime.HostBootID,
	}
}

func logMachineRuntimeTransition(ctx context.Context, message string, machine domain.Machine, before, after runtimeLogState) {
	arguments := []any{
		"machine", machine.Name, "machine_id", machine.ID, "state", machine.State,
		"previous_present", before.Present, "previous_generation", before.Generation, "previous_phase", before.Phase, "previous_pid_file", before.PIDFile,
	}
	arguments = append(arguments, logging.ProcessIdentity("previous", before.PID, before.ProcessStartTime, before.HostBootID)...)
	arguments = append(arguments, "current_present", after.Present, "current_generation", after.Generation, "current_phase", after.Phase, "current_pid_file", after.PIDFile)
	arguments = append(arguments, logging.ProcessIdentity("current", after.PID, after.ProcessStartTime, after.HostBootID)...)
	logging.Debug(ctx, message, arguments...)
}

func candidates(machines []domain.Machine) []identifier.Candidate {
	result := make([]identifier.Candidate, 0, len(machines))
	for _, machine := range machines {
		result = append(result, identifier.Candidate{ID: machine.ID, Name: machine.Name})
	}
	return result
}

func resolveNetworkCandidate(target string, networks []domain.Network) (identifier.Candidate, error) {
	items := make([]identifier.Candidate, 0, len(networks))
	for _, network := range networks {
		items = append(items, identifier.Candidate{ID: network.ID, Name: network.Name})
	}
	return identifier.Resolve(target, items)
}

func checkMachineConflicts(machine domain.Machine, existing []domain.Machine, excludeID string) error {
	localPublications := make(map[string]struct{}, len(machine.Publications))
	for _, publication := range machine.Publications {
		if publication.ListenAddress != "127.0.0.1" || publication.Protocol != "tcp" || publication.HostPort < 1 || publication.HostPort > 65535 || publication.GuestPort < 1 || publication.GuestPort > 65535 {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "port publication is invalid", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "host endpoint", Value: fmt.Sprintf("%s:%d", publication.ListenAddress, publication.HostPort)}, {Label: "guest endpoint", Value: fmt.Sprintf("%d/%s", publication.GuestPort, publication.Protocol)}}}
		}
		key := fmt.Sprintf("%s:%d/%s", publication.ListenAddress, publication.HostPort, publication.Protocol)
		if _, duplicate := localPublications[key]; duplicate {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "host port is already published", Fields: []diagnostic.Field{{Label: "host endpoint", Value: fmt.Sprintf("%s:%d", publication.ListenAddress, publication.HostPort)}, {Label: "existing machine", Value: machine.Name}, {Label: "existing guest port", Value: strconv.Itoa(publication.GuestPort)}}, Hint: "choose another host port or remove the existing publication"}
		}
		localPublications[key] = struct{}{}
		for _, other := range existing {
			if other.ID == excludeID {
				continue
			}
			for _, occupied := range other.Publications {
				if publication.ListenAddress == occupied.ListenAddress && publication.Protocol == occupied.Protocol && publication.HostPort == occupied.HostPort {
					return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "host port is already published", Fields: []diagnostic.Field{{Label: "host endpoint", Value: fmt.Sprintf("%s:%d", publication.ListenAddress, publication.HostPort)}, {Label: "existing machine", Value: other.Name}, {Label: "existing guest port", Value: strconv.Itoa(occupied.GuestPort)}}, Hint: "choose another host port or remove the existing publication"}
				}
			}
		}
	}
	networks := make(map[string]struct{}, len(machine.NICs))
	macs := make(map[string]struct{}, len(machine.NICs))
	for _, nic := range machine.NICs {
		networkIdentity := nic.NetworkID
		if networkIdentity == "" {
			networkIdentity = nic.NetworkName
		}
		if _, duplicate := networks[networkIdentity]; duplicate {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network is attached more than once", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "network", Value: nic.NetworkName}}, Hint: "specify each network only once"}
		}
		networks[networkIdentity] = struct{}{}
		if nic.MAC != "" {
			if _, duplicate := macs[nic.MAC]; duplicate {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "MAC address is used by more than one NIC", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "MAC address", Value: nic.MAC}}, Cause: ErrMACExists}
			}
			macs[nic.MAC] = struct{}{}
		}
	}
	volumes := make(map[string]struct{}, len(machine.Volumes))
	for _, attachment := range machine.Volumes {
		if attachment.VolumeID == "" {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "volume attachment is invalid", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "missing field", Value: "volume ID"}}}
		}
		if _, duplicate := volumes[attachment.VolumeID]; duplicate {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "volume is attached more than once", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "volume", Value: attachment.Name}}, Hint: "attach each volume only once"}
		}
		volumes[attachment.VolumeID] = struct{}{}
		for _, other := range existing {
			if other.ID == excludeID {
				continue
			}
			for _, occupied := range other.Volumes {
				if occupied.VolumeID == attachment.VolumeID {
					return &diagnostic.Error{
						Code: diagnostic.CodeConflict, Summary: "volume is already attached to a machine",
						Fields: []diagnostic.Field{{Label: "volume", Value: attachment.Name}, {Label: "existing machine", Value: other.Name}},
						Hint:   "destroy the existing machine before attaching the volume", Cause: ErrVolumeInUse,
					}
				}
			}
		}
	}
	for _, current := range existing {
		if current.ID == excludeID {
			continue
		}
		if current.Name == machine.Name {
			return &diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "machine name is already in use",
				Fields: []diagnostic.Field{
					{Label: "requested name", Value: machine.Name},
					{Label: "existing machine", Value: fmt.Sprintf("%s (%s)", current.Name, shortReference(current.ID))},
				},
				Hint: "choose a different machine name", Cause: ErrNameExists,
			}
		}
		if machine.VsockCID != 0 && current.VsockCID == machine.VsockCID {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "vsock CID is already in use", Fields: []diagnostic.Field{{Label: "requested CID", Value: strconv.FormatUint(uint64(machine.VsockCID), 10)}, {Label: "existing machine", Value: current.Name}}, Cause: ErrCIDExists}
		}
		for _, nic := range machine.NICs {
			for _, currentNIC := range current.NICs {
				if nic.MAC != "" && currentNIC.NetworkName == nic.NetworkName && currentNIC.MAC == nic.MAC {
					return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "MAC address is already in use on the network", Fields: []diagnostic.Field{{Label: "network", Value: nic.NetworkName}, {Label: "MAC address", Value: nic.MAC}, {Label: "existing machine", Value: current.Name}}, Cause: ErrMACExists}
				}
			}
		}
	}
	return nil
}
