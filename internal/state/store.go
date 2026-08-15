package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/macaddr"
)

var (
	ErrNameExists     = errors.New("machine name already exists")
	ErrNetworkExists  = errors.New("network name already exists")
	ErrNetworkInUse   = errors.New("network is in use")
	ErrMachineRunning = errors.New("machine must be stopped before it can be destroyed")
	ErrCIDExists      = errors.New("machine vsock CID already exists")
	ErrMACExists      = errors.New("machine MAC address already exists on network")
	ErrImageInUse     = errors.New("image is in use")
)

type ImageInUseError struct {
	Target   string
	Machines []identifier.Candidate
}

func (e *ImageInUseError) Error() string {
	return fmt.Sprintf("%s: %q is referenced by %d machine(s)", ErrImageInUse, e.Target, len(e.Machines))
}

func (e *ImageInUseError) Unwrap() error { return ErrImageInUse }

func (s *Store) AddImage(image domain.Image) error {
	return s.write(func(conn *sql.Conn) error {
		return addImageVersion(conn, image)
	})
}

// AddImportedImage publishes one local name version without moving an existing
// name unless replace is explicit. It reports false for an idempotent import of
// the artifact already selected by that name.
func (s *Store) AddImportedImage(image domain.Image, replace bool) (bool, error) {
	added := false
	err := s.write(func(conn *sql.Conn) error {
		if err := validateImageArtifactCollision(conn, image); err != nil {
			return err
		}
		var currentHash string
		err := conn.QueryRowContext(context.Background(), `SELECT v.artifact_hash
FROM image_tags t JOIN image_versions v ON v.id = t.version_id WHERE t.name = ?`, image.Tag).Scan(&currentHash)
		if err == nil {
			if currentHash == image.Hash {
				return nil
			}
			if !replace {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "image name already points to a different artifact", Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "current hash", Value: currentHash}, {Label: "imported hash", Value: image.Hash}}, Hint: fmt.Sprintf("use '--replace' to publish the import as the next version of %q", image.Tag)}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("inspect image name %q: %w", image.Tag, err)
		}
		if err := addImageVersion(conn, image); err != nil {
			return err
		}
		added = true
		return nil
	})
	return added, err
}

func addImageVersion(conn *sql.Conn, image domain.Image) error {
	if image.Version == 0 {
		if err := conn.QueryRowContext(context.Background(), `SELECT coalesce(max(version), 0) + 1
FROM image_versions WHERE name = ?`, image.Tag).Scan(&image.Version); err != nil {
			return fmt.Errorf("allocate image %q version: %w", image.Tag, err)
		}
	}
	if image.Hash == "" {
		image.Hash = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(image.ID)))
	}
	if image.IdentityVersion == 0 {
		image.IdentityVersion = 1
	}
	if err := validateImageArtifactCollision(conn, image); err != nil {
		return err
	}
	if err := insertImage(conn, image); err != nil {
		return fmt.Errorf("add image %q: %w", image.Tag, err)
	}
	if _, err := conn.ExecContext(context.Background(), `INSERT INTO image_tags (name, version_id, updated_at)
VALUES (?, ?, ?) ON CONFLICT(name) DO UPDATE SET version_id = excluded.version_id,
updated_at = excluded.updated_at`, image.Tag, image.ID, formatTime(image.CreatedAt)); err != nil {
		return fmt.Errorf("tag image %q: %w", image.Tag, err)
	}
	return nil
}

func (s *Store) ListImages() ([]domain.Image, error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	return withRead(db, listImages)
}

func (s *Store) ResolveImage(target string) (domain.Image, error) {
	images, err := s.ListImages()
	if err != nil {
		return domain.Image{}, err
	}
	for _, image := range images {
		if image.Tag == target && image.Current {
			return image, nil
		}
	}
	candidate, err := resolveImageVersionCandidate(target, images)
	if err != nil {
		return domain.Image{}, resourceLookupError("image", target, "hash", "image list", err)
	}
	var matches []domain.Image
	for _, image := range images {
		if strings.TrimPrefix(strings.ToLower(image.Hash), "sha256:") == candidate.ID {
			matches = append(matches, image)
		}
	}
	if len(matches) != 0 {
		sort.SliceStable(matches, func(i, j int) bool {
			if matches[i].Current != matches[j].Current {
				return matches[i].Current
			}
			if !matches[i].CreatedAt.Equal(matches[j].CreatedAt) {
				return matches[i].CreatedAt.After(matches[j].CreatedAt)
			}
			return matches[i].Version > matches[j].Version
		})
		return matches[0], nil
	}
	return domain.Image{}, resourceLookupError("image", target, "hash", "image list", identifier.ErrNotFound)
}

// CheckImageBuild prevents a legacy, externally-owned artifact from being
// overwritten by a builder while an existing machine still depends on it.
func (s *Store) CheckImageBuild(name string) error {
	images, err := s.ListImages()
	if err != nil {
		return err
	}
	machines, err := s.List()
	if err != nil {
		return err
	}
	legacy := make(map[string]domain.Image)
	for _, image := range images {
		if !image.Managed {
			legacy[image.ID] = image
		}
	}
	for _, machine := range machines {
		if image, used := legacy[machine.BackingImageID]; used {
			return fmt.Errorf("cannot build image %q: machine %q uses legacy image %q version %d at %s; destroy the machine before building", name, machine.Name, image.Tag, image.Version, image.DiskPath)
		}
	}
	return nil
}

func (s *Store) RemoveImage(target string) ([]domain.Image, error) {
	var removed []domain.Image
	err := s.write(func(conn *sql.Conn) error {
		images, err := listImages(conn)
		if err != nil {
			return err
		}
		deletingByName := false
		for _, image := range images {
			if image.Tag == target {
				deletingByName = true
				removed = append(removed, image)
			}
		}
		if len(removed) == 0 {
			candidate, resolveErr := resolveImageVersionCandidate(target, images)
			if resolveErr != nil {
				return resolveErr
			}
			for _, image := range images {
				if strings.TrimPrefix(strings.ToLower(image.Hash), "sha256:") == candidate.ID {
					removed = append(removed, image)
				}
			}
		}
		machines, err := listMachines(conn)
		if err != nil {
			return err
		}
		ids := make(map[string]struct{}, len(removed))
		for _, image := range removed {
			ids[image.ID] = struct{}{}
		}
		var blockers []identifier.Candidate
		for _, machine := range machines {
			if _, used := ids[machine.BackingImageID]; used {
				blockers = append(blockers, identifier.Candidate{ID: machine.ID, Name: machine.Name})
			}
		}
		if len(blockers) != 0 {
			sort.Slice(blockers, func(i, j int) bool { return blockers[i].Name < blockers[j].Name })
			cause := &ImageInUseError{Target: target, Machines: blockers}
			lines := make([]string, 0, len(blockers))
			for _, blocker := range blockers {
				lines = append(lines, fmt.Sprintf("%s  %s", shortReference(blocker.ID), blocker.Name))
			}
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "image cannot be deleted while machines use it", Fields: []diagnostic.Field{{Label: "requested image", Value: target}, {Label: "dependent machines", Lines: lines}}, Hint: fmt.Sprintf("destroy the machines first, or use 'vm image delete --force %s'", target), Cause: cause}
		}
		if _, err := conn.ExecContext(context.Background(), `DELETE FROM image_tags
WHERE version_id IN (`+placeholders(len(removed))+`)`, imageIDs(removed)...); err != nil {
			return fmt.Errorf("untag image %q: %w", target, err)
		}
		if _, err := conn.ExecContext(context.Background(), `DELETE FROM image_versions
WHERE id IN (`+placeholders(len(removed))+`)`, imageIDs(removed)...); err != nil {
			return fmt.Errorf("remove image %q: %w", target, err)
		}
		if !deletingByName {
			names := make(map[string]struct{}, len(removed))
			for _, image := range removed {
				names[image.Tag] = struct{}{}
			}
			for name := range names {
				if _, err := conn.ExecContext(context.Background(), `INSERT INTO image_tags (name, version_id, updated_at)
SELECT name, id, created_at FROM image_versions WHERE name = ? ORDER BY version DESC LIMIT 1
				ON CONFLICT(name) DO UPDATE SET version_id = excluded.version_id, updated_at = excluded.updated_at`, name); err != nil {
					return fmt.Errorf("retag image %q: %w", name, err)
				}
			}
		}
		if err := removeUnreferencedImageArtifacts(conn, removed); err != nil {
			return err
		}
		return nil
	})
	return removed, err
}

func (s *Store) PruneImages() ([]domain.Image, error) {
	var removed []domain.Image
	err := s.write(func(conn *sql.Conn) error {
		images, err := listImages(conn)
		if err != nil {
			return err
		}
		machines, err := listMachines(conn)
		if err != nil {
			return err
		}
		usedVersions := make(map[string]struct{}, len(machines))
		for _, machine := range machines {
			if machine.BackingImageID != "" {
				usedVersions[machine.BackingImageID] = struct{}{}
			}
		}
		for _, image := range images {
			if image.Current {
				continue
			}
			if _, used := usedVersions[image.ID]; used {
				continue
			}
			if _, err := conn.ExecContext(context.Background(), `DELETE FROM image_versions WHERE id = ?`, image.ID); err != nil {
				return fmt.Errorf("prune image %q: %w", image.Tag, err)
			}
			removed = append(removed, image)
		}
		if err := removeUnreferencedImageArtifacts(conn, removed); err != nil {
			return err
		}
		return nil
	})
	return removed, err
}

func resolveImageVersionCandidate(target string, images []domain.Image) (identifier.Candidate, error) {
	target = strings.TrimPrefix(strings.ToLower(target), "sha256:")
	items := make([]identifier.Candidate, 0, len(images))
	seen := make(map[string]struct{}, len(images))
	for _, image := range images {
		hash := strings.TrimPrefix(strings.ToLower(image.Hash), "sha256:")
		if _, exists := seen[hash]; exists {
			continue
		}
		seen[hash] = struct{}{}
		items = append(items, identifier.Candidate{ID: hash, Name: fmt.Sprintf("%s:v%d", image.Tag, image.Version)})
	}
	return identifier.Resolve(target, items)
}

func validateImageArtifactCollision(conn *sql.Conn, image domain.Image) error {
	var existing domain.Image
	var bootOnce, managed int
	var probes sql.NullString
	err := conn.QueryRowContext(context.Background(), `SELECT disk_path, format, arch, cpus,
memory_mib, boot_once_network, ssh_user, probes_json, size_bytes, content_digest,
managed, identity_version FROM image_artifacts WHERE hash = ?`, image.Hash).Scan(
		&existing.DiskPath, &existing.Format, &existing.Arch, &existing.CPUs,
		&existing.MemoryMiB, &bootOnce, &existing.SSHUser, &probes, &existing.SizeBytes,
		&existing.ContentDigest, &managed, &existing.IdentityVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect image artifact %q: %w", image.Hash, err)
	}
	existing.BootOnceNetwork, existing.Managed = bootOnce != 0, managed != 0
	if err := decodeOptionalJSON(probes, &existing.Probes); err != nil {
		return fmt.Errorf("decode image artifact %q probes: %w", image.Hash, err)
	}
	left, _ := json.Marshal(struct {
		Format          string
		Arch            string
		CPUs            int
		MemoryMiB       int
		BootOnceNetwork bool
		SSHUser         string
		Probes          *domain.ProbeRegistration
		SizeBytes       int64
		ContentDigest   string
		Managed         bool
		IdentityVersion int
	}{image.Format, image.Arch, image.CPUs, image.MemoryMiB, image.BootOnceNetwork,
		image.SSHUser, image.Probes, image.SizeBytes, image.ContentDigest, image.Managed, image.IdentityVersion})
	right, _ := json.Marshal(struct {
		Format          string
		Arch            string
		CPUs            int
		MemoryMiB       int
		BootOnceNetwork bool
		SSHUser         string
		Probes          *domain.ProbeRegistration
		SizeBytes       int64
		ContentDigest   string
		Managed         bool
		IdentityVersion int
	}{existing.Format, existing.Arch, existing.CPUs, existing.MemoryMiB, existing.BootOnceNetwork,
		existing.SSHUser, existing.Probes, existing.SizeBytes, existing.ContentDigest, existing.Managed, existing.IdentityVersion})
	if string(left) != string(right) {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image hash conflicts with different artifact metadata", Fields: []diagnostic.Field{{Label: "hash", Value: image.Hash}}, Hint: "preserve the existing artifact and inspect the import or build metadata"}
	}
	return nil
}

func removeUnreferencedImageArtifacts(conn *sql.Conn, images []domain.Image) error {
	seen := make(map[string]struct{}, len(images))
	for _, image := range images {
		if _, exists := seen[image.Hash]; exists {
			continue
		}
		seen[image.Hash] = struct{}{}
		if _, err := conn.ExecContext(context.Background(), `DELETE FROM image_artifacts
WHERE hash = ? AND NOT EXISTS (SELECT 1 FROM image_versions WHERE artifact_hash = ?)`, image.Hash, image.Hash); err != nil {
			return fmt.Errorf("remove image artifact %q: %w", image.Hash, err)
		}
	}
	return nil
}

func imageIDs(images []domain.Image) []any {
	ids := make([]any, len(images))
	for index := range images {
		ids[index] = images[index].ID
	}
	return ids
}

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

func (s *Store) AddNetwork(network domain.Network) error {
	return s.write(func(conn *sql.Conn) error {
		networks, err := listNetworks(conn)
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
		if err := insertNetwork(conn, network); err != nil {
			return fmt.Errorf("add network %q: %w", network.Name, err)
		}
		return nil
	})
}

func (s *Store) EnsureDefaultNetwork(network domain.Network) (domain.Network, error) {
	var result domain.Network
	err := s.write(func(conn *sql.Conn) error {
		networks, err := listNetworks(conn)
		if err != nil {
			return err
		}
		for _, existing := range networks {
			if existing.Name == "default" {
				result = existing
				return nil
			}
		}
		if err := insertNetwork(conn, network); err != nil {
			return fmt.Errorf("add default network: %w", err)
		}
		result = network
		return nil
	})
	return result, err
}

func (s *Store) ListNetworks() ([]domain.Network, error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	return withRead(db, listNetworks)
}

func (s *Store) ResolveNetwork(target string) (domain.Network, error) {
	networks, err := s.ListNetworks()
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

func (s *Store) ListNetworkExports() ([]domain.NetworkExport, error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	return withRead(db, listNetworkExports)
}

func (s *Store) NetworkExport(networkID string) (domain.NetworkExport, error) {
	exports, err := s.ListNetworkExports()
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

func (s *Store) AddNetworkExport(export domain.NetworkExport) error {
	return s.write(func(conn *sql.Conn) error {
		if err := insertNetworkExport(conn, export); err != nil {
			return fmt.Errorf("add network export: %w", err)
		}
		return nil
	})
}

func (s *Store) UpdateNetworkExport(export domain.NetworkExport) error {
	return s.write(func(conn *sql.Conn) error {
		result, err := conn.ExecContext(context.Background(), `UPDATE network_exports SET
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

func (s *Store) RemoveNetworkExport(id string) error {
	return s.write(func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `DELETE FROM network_exports WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("remove network export: %w", err)
		}
		return nil
	})
}

func (s *Store) RemoveNetwork(target string) (domain.Network, error) {
	var removed domain.Network
	err := s.write(func(conn *sql.Conn) error {
		networks, err := listNetworks(conn)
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
			machines, err := listMachines(conn)
			if err != nil {
				return err
			}
			var attached []string
			for _, machine := range machines {
				for _, nic := range machine.NICs {
					if nic.NetworkID == network.ID || nic.NetworkName == network.Name {
						attached = append(attached, fmt.Sprintf("%s  %s", shortReference(machine.ID), machine.Name))
						break
					}
				}
			}
			if len(attached) != 0 {
				sort.Strings(attached)
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while machines use it", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "attached machines", Lines: attached}}, Hint: "destroy the attached machines before deleting the network", Cause: ErrNetworkInUse}
			}
			exports, err := listNetworkExports(conn)
			if err != nil {
				return err
			}
			for _, export := range exports {
				if export.NetworkID == network.ID && (export.DesiredState == domain.ExportVisible || export.OperationState == domain.ExportApplying) {
					return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network cannot be deleted while it is exported", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}}, Hint: fmt.Sprintf("run 'vm network hide %s' first", network.Name), Cause: ErrNetworkInUse}
				}
			}
			if _, err := conn.ExecContext(context.Background(), `DELETE FROM networks WHERE id = ?`, network.ID); err != nil {
				return fmt.Errorf("remove network %q: %w", network.Name, err)
			}
			removed = network
			return nil
		}
		return resourceLookupError("network", target, "ID", "network list", identifier.ErrNotFound)
	})
	return removed, err
}

func (s *Store) List() ([]domain.Machine, error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	return withRead(db, listMachines)
}

func (s *Store) Add(machine domain.Machine) error {
	return s.write(func(conn *sql.Conn) error {
		if machine.Image != "" && machine.BackingImageID == "" {
			images, err := listImages(conn)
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
		machines, err := listMachines(conn)
		if err != nil {
			return err
		}
		if err := checkMachineConflicts(machine, machines, ""); err != nil {
			return err
		}
		if err := insertMachine(conn, machine); err != nil {
			return fmt.Errorf("add machine %q: %w", machine.Name, err)
		}
		return nil
	})
}

func (s *Store) Clone(target string, clone domain.Machine) (domain.Machine, error) {
	var result domain.Machine
	err := s.write(func(conn *sql.Conn) error {
		machines, err := listMachines(conn)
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
			if source.State != domain.MachineStopped {
				return fmt.Errorf("%w: %q is %s", ErrMachineRunning, source.Name, source.State)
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
			if clone.DiskPath != "" {
				result.DiskPath = clone.DiskPath
			}
			if clone.ConfigDrivePath != "" {
				result.ConfigDrivePath = clone.ConfigDrivePath
			}
			result.State = domain.MachineStopped
			result.Runtime = nil
			result.Publications = nil
			result.ReadinessObservation = nil
			result.HealthObservation = nil
			result.CreatedAt = clone.CreatedAt
			if err := checkMachineConflicts(result, machines, ""); err != nil {
				return err
			}
			if err := insertMachine(conn, result); err != nil {
				return fmt.Errorf("clone machine %q: %w", clone.Name, err)
			}
			return nil
		}
		return identifier.ErrNotFound
	})
	return result, err
}

func (s *Store) Update(target string, update func(*domain.Machine) error) (domain.Machine, error) {
	var result domain.Machine
	err := s.write(func(conn *sql.Conn) error {
		machines, err := listMachines(conn)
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
			if err := update(&machine); err != nil {
				return err
			}
			if err := checkMachineConflicts(machine, machines, oldID); err != nil {
				return err
			}
			if err := replaceMachine(conn, oldID, machine); err != nil {
				return fmt.Errorf("update machine %q: %w", machine.Name, err)
			}
			result = machine
			return nil
		}
		return identifier.ErrNotFound
	})
	return result, err
}

func (s *Store) Resolve(target string) (domain.Machine, error) {
	machines, err := s.List()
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

func (s *Store) Remove(target string) (domain.Machine, error) {
	var removed domain.Machine
	err := s.write(func(conn *sql.Conn) error {
		machines, err := listMachines(conn)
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
			if len(machine.Publications) != 0 {
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "machine cannot be destroyed while ports are published",
					Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "published ports", Value: strconv.Itoa(len(machine.Publications))}},
					Hint:   fmt.Sprintf("use 'vm destroy --force %s' to unpublish its ports and destroy it", machine.Name),
				}
			}
			if machine.State != domain.MachineStopped {
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "machine cannot be destroyed",
					Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required state", Value: "stopped"}},
					Hint:   fmt.Sprintf("run 'vm stop %s' first, or use 'vm destroy --force %s'", machine.Name, machine.Name), Cause: ErrMachineRunning,
				}
			}
			if _, err := conn.ExecContext(context.Background(), `DELETE FROM machines WHERE id = ?`, machine.ID); err != nil {
				return fmt.Errorf("remove machine %q: %w", machine.Name, err)
			}
			removed = machine
			return nil
		}
		return resourceLookupError("machine", target, "ID", "list", identifier.ErrNotFound)
	})
	return removed, err
}

// ReconcileRuntimes atomically clears runtime records that still match a stale
// snapshot inspected by the caller. Matching the PID file prevents an older
// reconciliation pass from stopping a machine that has since been restarted.
func (s *Store) ReconcileRuntimes(stale map[string]string) ([]domain.Machine, error) {
	var reconciled []domain.Machine
	err := s.write(func(conn *sql.Conn) error {
		machines, err := listMachines(conn)
		if err != nil {
			return err
		}
		for _, machine := range machines {
			pidFile, ok := stale[machine.ID]
			if !ok || machine.Runtime == nil || machine.Runtime.PIDFile != pidFile || machine.State == domain.MachineStopped {
				continue
			}
			reconciled = append(reconciled, machine)
			result, err := conn.ExecContext(context.Background(), `UPDATE machines SET state = 'stopped'
WHERE id = ? AND state != 'stopped' AND EXISTS (
    SELECT 1 FROM machine_runtimes WHERE machine_id = machines.id AND pid_file = ?
)`, machine.ID, pidFile)
			if err != nil {
				return fmt.Errorf("reconcile machine %q: %w", machine.Name, err)
			}
			changed, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("reconcile machine %q: %w", machine.Name, err)
			}
			if changed == 0 {
				reconciled = reconciled[:len(reconciled)-1]
				continue
			}
			if _, err := conn.ExecContext(context.Background(), `DELETE FROM machine_runtimes WHERE machine_id = ?`, machine.ID); err != nil {
				return fmt.Errorf("clear runtime for machine %q: %w", machine.Name, err)
			}
			if _, err := conn.ExecContext(context.Background(), `DELETE FROM machine_observations WHERE machine_id = ?`, machine.ID); err != nil {
				return fmt.Errorf("clear observations for machine %q: %w", machine.Name, err)
			}
		}
		return nil
	})
	return reconciled, err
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
