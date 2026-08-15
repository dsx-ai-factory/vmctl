package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/pressly/goose/v3"
)

func TestStoreLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	machine := domain.Machine{ID: "bb000000-0000-4000-8000-000000000000", Name: "node", State: domain.MachineStopped, CreatedAt: time.Now()}
	if err := store.Add(machine); err != nil {
		t.Fatal(err)
	}
	got, err := New(dir).Resolve("b")
	if err != nil || got.Name != "node" {
		t.Fatalf("Resolve(b) = %#v, %v", got, err)
	}
	removed, err := store.Remove("node")
	if err != nil || removed.ID != machine.ID {
		t.Fatalf("Remove(node) = %#v, %v", removed, err)
	}
	if machines, err := store.List(); err != nil || len(machines) != 0 {
		t.Fatalf("List() = %#v, %v", machines, err)
	}
}

func TestGuestEnvironmentPersists(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	machine := domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000000", Name: "dhcp",
		ConfigDrivePath: "/state/machines/aa/config-drive.img",
		Env:             map[string]string{"DHCP_CIDR": "10.0.0.0/8", "EMPTY": ""},
		State:           domain.MachineStopped, CreatedAt: time.Now(),
	}
	if err := store.Add(machine); err != nil {
		t.Fatal(err)
	}
	got, err := New(dir).Resolve("dhcp")
	if err != nil {
		t.Fatal(err)
	}
	if got.ConfigDrivePath != machine.ConfigDrivePath || !reflect.DeepEqual(got.Env, machine.Env) {
		t.Fatalf("persisted guest environment = %#v, drive %q", got.Env, got.ConfigDrivePath)
	}
}

func TestPortPublicationsPersistAndReserveHostPort(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	publication := domain.PortPublication{ListenAddress: "127.0.0.1", HostPort: 8888, GuestPort: 80, Protocol: "tcp"}
	first := domain.Machine{ID: "aa000000-0000-4000-8000-000000000000", Name: "web", AllowEgress: true, Publications: []domain.PortPublication{publication}, State: domain.MachineStopped, CreatedAt: time.Now()}
	if err := store.Add(first); err != nil {
		t.Fatal(err)
	}
	got, err := New(dir).Resolve("web")
	if err != nil || len(got.Publications) != 1 || got.Publications[0] != publication {
		t.Fatalf("persisted publications = %#v, %v", got.Publications, err)
	}
	second := domain.Machine{ID: "bb000000-0000-4000-8000-000000000000", Name: "other", AllowEgress: true, Publications: []domain.PortPublication{publication}, State: domain.MachineStopped, CreatedAt: time.Now()}
	if err := store.Add(second); err == nil || !strings.Contains(err.Error(), "already published") {
		t.Fatalf("duplicate host port error = %v", err)
	}
	if _, err := store.Remove("web"); err == nil || !strings.Contains(err.Error(), "destroy --force web") {
		t.Fatalf("remove published machine error = %v", err)
	}
}

func TestImageRemovalAndPruning(t *testing.T) {
	store := New(t.TempDir())
	now := time.Now()
	images := []domain.Image{
		{ID: "aa000000-0000-4000-8000-000000000000", Tag: "used", DiskPath: "/images/used.qcow2", CreatedAt: now},
		{ID: "bb000000-0000-4000-8000-000000000000", Tag: "unused", DiskPath: "/images/unused.qcow2", CreatedAt: now.Add(time.Second)},
		{ID: "cc000000-0000-4000-8000-000000000000", Tag: "delete-me", DiskPath: "/images/delete.qcow2", CreatedAt: now.Add(2 * time.Second)},
	}
	for _, image := range images {
		if err := store.AddImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Add(domain.Machine{ID: "machine-id", Name: "node", Image: "used", State: domain.MachineStopped, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	removed, err := store.RemoveImage("delete-me")
	if err != nil || len(removed) != 1 || removed[0].Tag != "delete-me" {
		t.Fatalf("RemoveImage(cc) = %#v, %v", removed, err)
	}
	pruned, err := store.PruneImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(pruned) != 0 {
		t.Fatalf("PruneImages() = %#v, want no dangling versions", pruned)
	}
	remaining, err := store.ListImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 {
		t.Fatalf("ListImages() = %#v, want used and unused current images", remaining)
	}
}

func TestRemoveImageReportsAmbiguousPrefix(t *testing.T) {
	store := New(t.TempDir())
	for _, image := range []domain.Image{
		{ID: "aa000000-0000-4000-8000-000000000000", Hash: "aa000000", Tag: "one"},
		{ID: "ab000000-0000-4000-8000-000000000000", Hash: "ab000000", Tag: "two"},
	} {
		if err := store.AddImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.RemoveImage("a"); err == nil {
		t.Fatal("RemoveImage(a) succeeded, want ambiguous error")
	} else {
		var ambiguous *identifier.AmbiguousError
		if !errors.As(err, &ambiguous) {
			t.Fatalf("RemoveImage(a) error = %T %v", err, err)
		}
	}
}

func TestFreshStoreCreatesSecureSQLiteState(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if machines, err := store.List(); err != nil || len(machines) != 0 {
		t.Fatalf("List() = %#v, %v", machines, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{databaseName, lockName} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s mode = %o, want owner-only", name, info.Mode().Perm())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state.json stat error = %v, want not exist", err)
	}
}

func TestDatabasePragmas(t *testing.T) {
	store := New(t.TempDir())
	db, err := store.database()
	if err != nil {
		t.Fatal(err)
	}
	var journalMode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}
	for name, want := range map[string]int{
		"busy_timeout": 5000,
		"foreign_keys": 1,
		"synchronous":  2,
	} {
		var got int
		if err := db.QueryRow(`PRAGMA ` + name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s = %d, want %d", name, got, want)
		}
	}
}

func TestSQLiteRoundTripsAllNestedState(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 13, 12, 34, 56, 789, time.UTC)
	exitCode := 7
	registration := &domain.ProbeRegistration{Version: 1, Readiness: &domain.ProbeSpec{
		Provider: "ssh", User: "vm", Command: []string{"true"}, Timeout: domain.ProbeDuration(time.Second), Attempts: 2,
	}}
	override := &domain.ProbeOverride{Version: 1, HealthDisabled: true}
	wantMachine := domain.Machine{
		ID: "machine-id", Name: "node", Image: "demo/base", DiskPath: "/disk", Arch: "x86_64",
		Profile: "smart", MachineType: "q35", CPUModel: "host", NICModel: "virtio-net-pci",
		Firmware: "/firmware", CPUs: 4, MemoryMiB: 2048,
		NICs: []domain.MachineNIC{
			{NetworkID: "network-id", NetworkName: "lab", MAC: "02:00:00:00:00:01", IP: "10.0.0.2/24"},
			{NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02", IP: "10.1.0.2/24"},
		},
		AllowEgress: true, BootOnceNetwork: true, VsockCID: 42, SSHUser: "vm",
		ImageProbes: registration, ProbeOverride: override, Probes: registration,
		ReadinessObservation: &domain.ProbeObservation{Kind: "readiness", Status: domain.ProbeHealthy, ObservedAt: now, BootID: "boot", ExitCode: &exitCode, Detail: "ready\nnow"},
		HealthObservation:    &domain.ProbeObservation{Kind: "health", Status: domain.ProbeUnhealthy, ObservedAt: now, BootID: "boot", Detail: "not ready"},
		State:                domain.MachineRunning,
		Runtime: &domain.Runtime{PIDFile: "/pid", QMPPath: "/qmp", LogPath: "/log", NICs: []domain.RuntimeNIC{
			{NetworkID: "network-id", Tap: "tap0"}, {NetworkID: "data-id", Tap: "tap1"},
		}, BootID: "boot", GuestAgentPath: "/ga", SerialPath: "/serial", NamespacePID: 123},
		CreatedAt: now, Stack: "demo",
	}
	wantNetwork := domain.Network{ID: "network-id", Name: "lab", Bridge: "vmbr0", MTU: 9000, CreatedAt: now, Stack: "demo"}
	wantImage := domain.Image{ID: "image-id", Tag: "demo/base", DiskPath: "/base", Format: "qcow2", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, BootOnceNetwork: true, SSHUser: "vm", Probes: registration, CreatedAt: now}
	store := New(dir)
	if err := store.AddNetwork(wantNetwork); err != nil {
		t.Fatal(err)
	}
	if err := store.AddImage(wantImage); err != nil {
		t.Fatal(err)
	}
	wantImage, err := store.ResolveImage(wantImage.Tag)
	if err != nil {
		t.Fatal(err)
	}
	wantMachine.BackingImageID = wantImage.ID
	wantMachine.BackingImageHash = wantImage.Hash
	if err := store.Add(wantMachine); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = New(dir)
	gotMachine, err := store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	gotNetwork, err := store.ResolveNetwork("lab")
	if err != nil {
		t.Fatal(err)
	}
	gotImage, err := store.ResolveImage("demo/base")
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, gotMachine, wantMachine)
	assertJSONEqual(t, gotNetwork, wantNetwork)
	assertJSONEqual(t, gotImage, wantImage)
}

func TestStoreRejectsFutureDatabaseSchema(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if _, err := store.List(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := openDatabase(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	var currentVersion int
	if err := db.QueryRow(`SELECT max(version_id) FROM goose_db_version WHERE is_applied = 1`).Scan(&currentVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, currentVersion+1); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir).List(); err == nil {
		t.Fatal("List() accepted a future database schema")
	}
}

func TestFreshStoreRunsEmbeddedMigrations(t *testing.T) {
	store := New(t.TempDir())
	db, err := store.database()
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := db.QueryRow(`SELECT max(version_id) FROM goose_db_version WHERE is_applied = 1`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 8 {
		t.Fatalf("migration version = %d, want 8", version)
	}
	for _, table := range []string{"machine_nics", "machine_runtime_nics", "network_exports", "machine_port_publications", "machine_environment", "image_artifacts", "image_versions", "image_tags", "stack_deployments", "stack_pairs", "stack_pair_segments"} {
		var exists int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists != 1 {
			t.Fatalf("migration did not create %s", table)
		}
	}
}

func TestStackPairRoundTrip(t *testing.T) {
	store := New(t.TempDir())
	now := time.Now().UTC().Truncate(time.Second)
	deployment := domain.StackDeployment{ID: "bb000000-0000-4000-8000-000000000001", StackName: "site-a", SourceIdentity: "/site-a/vm.yaml", CreatedAt: now}
	if err := store.AddStackDeployment(deployment); err != nil {
		t.Fatal(err)
	}
	pair := domain.StackPair{
		ID: "bb000000-0000-4000-8000-000000000002", LocalDeploymentID: deployment.ID,
		Role: domain.PairOfferer, PrivateKeyPath: "/secret", PublicKey: "public",
		LocalAddress: "fd00::/127", RemoteAddress: "fd00::1/127", ListenPort: 51820,
		AdvertisedEndpoint: "203.0.113.10:51820", WireGuardMTU: 1380, InterfaceName: "vmpbb000000",
		State: domain.PairPending, OperationState: domain.PairReady, OfferDigest: "digest",
		Segments:  []domain.PairSegment{{NetworkName: "provisioning", SegmentID: "bb000000-0000-4000-8000-000000000003", VNI: 7700, Port: 4789, MTU: 1300}},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.AddStackPair(pair); err != nil {
		t.Fatal(err)
	}
	got, err := store.StackPairForDeployment(deployment.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != pair.ID || len(got.Segments) != 1 || got.Segments[0].NetworkName != "provisioning" {
		t.Fatalf("stack pair = %#v", got)
	}
	got.RemoteDeploymentID = "bb000000-0000-4000-8000-000000000004"
	got.RemotePublicKey = "remote"
	got.State = domain.PairPaired
	if err := store.UpdateStackPair(got); err != nil {
		t.Fatal(err)
	}
	updated, err := store.StackPair(pair.ID[:8])
	if err != nil || updated.RemotePublicKey != "remote" || updated.State != domain.PairPaired {
		t.Fatalf("updated pair = %#v, %v", updated, err)
	}
}

func TestGooseUpgradesVersionTwoStateWithEmptyExports(t *testing.T) {
	dir := t.TempDir()
	db, err := openDatabase(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	migrationFS, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(context.Background(), 2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO networks VALUES ('network-id', 'lab', 'vmbr0', 1500, '2026-08-14T00:00:00Z', '')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store := New(dir)
	exports, err := store.ListNetworkExports()
	if err != nil {
		t.Fatal(err)
	}
	if len(exports) != 0 {
		t.Fatalf("exports after version 2 upgrade = %#v", exports)
	}
	if network, err := store.ResolveNetwork("lab"); err != nil || network.ID != "network-id" {
		t.Fatalf("network after version 2 upgrade = %#v, %v", network, err)
	}
}

func TestGooseUpgradesVersionFourStateWithEmptyEnvironment(t *testing.T) {
	dir := t.TempDir()
	db, err := openDatabase(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	migrationFS, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(context.Background(), 4); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO machines VALUES (
'machine-id', 'node', '', '', 'x86_64', '', '', '', '', '', 1, 512,
'default', '', '', 0, 0, 3, 'vm', 'stopped', '2026-08-14T00:00:00Z', '')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	machine, err := New(dir).Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if machine.ConfigDrivePath != "" || len(machine.Env) != 0 {
		t.Fatalf("version 4 environment = %#v, drive = %q", machine.Env, machine.ConfigDrivePath)
	}
}

func TestGooseUpgradesVersionFiveImagesAndPinsMachines(t *testing.T) {
	dir := t.TempDir()
	db, err := openDatabase(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	migrationFS, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(context.Background(), 5); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO images (
id, tag, disk_path, format, arch, cpus, memory_mib, boot_once_network, ssh_user, created_at
) VALUES ('legacy-image', 'base', '/legacy/base.qcow2', 'qcow2', 'x86_64', 2, 1024, 0, 'vm', '2026-08-14T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO machines (
id, name, image, disk_path, arch, profile, machine_type, cpu_model, nic_model,
firmware, cpus, memory_mib, network_name, mac, ip, allow_egress,
boot_once_network, vsock_cid, ssh_user, state, created_at, stack, config_drive_path
) VALUES ('legacy-machine', 'node', 'base', '/machines/node/disk.qcow2', 'x86_64',
'', '', '', '', '', 2, 1024, '', '', '', 0, 0, 3, 'vm', 'stopped',
'2026-08-14T00:00:00Z', '', '')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store := New(dir)
	image, err := store.ResolveImage("base")
	if err != nil {
		t.Fatal(err)
	}
	machine, err := store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if image.Version != 1 || image.Hash != "legacy-image" || image.Managed {
		t.Fatalf("migrated legacy image = %#v", image)
	}
	if machine.BackingImageID != image.ID || machine.BackingImageHash != image.Hash {
		t.Fatalf("migrated machine backing = %#v", machine)
	}
	if err := store.CheckImageBuild("base"); err == nil || !strings.Contains(err.Error(), "destroy the machine") {
		t.Fatalf("legacy rebuild guard error = %v", err)
	}
}

func TestGooseUpgradesVersionSevenImagesToArtifacts(t *testing.T) {
	dir := t.TempDir()
	db, err := openDatabase(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	migrationFS, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(context.Background(), 7); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO image_versions (
id, name, version, hash, disk_path, format, arch, cpus, memory_mib,
boot_once_network, ssh_user, size_bytes, content_digest, managed, created_at
) VALUES ('version-id', 'base', 1, 'sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
'/state/images/aa/disk.qcow2', 'qcow2', 'x86_64', 2, 1024, 0, 'vm', 4,
'sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb', 1,
'2026-08-14T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO image_tags VALUES ('base', 'version-id', '2026-08-14T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	image, err := New(dir).ResolveImage("base")
	if err != nil {
		t.Fatal(err)
	}
	if image.IdentityVersion != 1 || image.Hash != "sha256:"+strings.Repeat("a", 64) || image.DiskPath != "/state/images/aa/disk.qcow2" {
		t.Fatalf("migrated artifact = %#v", image)
	}
}

func TestNetworkExportLifecycleAndPersistence(t *testing.T) {
	store := New(t.TempDir())
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500, CreatedAt: now}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	want := domain.NetworkExport{
		ID: "export-id", NetworkID: network.ID, HostInterface: "vmxexportid",
		NetworkInterface: "vmeexportid", HostMAC: "02:76:6d:00:00:01", MTU: 1500,
		DesiredState: domain.ExportHidden, OperationState: domain.ExportApplying,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := store.AddNetworkExport(want); err != nil {
		t.Fatal(err)
	}
	want.DesiredState = domain.ExportVisible
	want.OperationState = domain.ExportReady
	want.UpdatedAt = now.Add(time.Second)
	if err := store.UpdateNetworkExport(want); err != nil {
		t.Fatal(err)
	}
	got, err := store.NetworkExport(network.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, got, want)
	if err := store.RemoveNetworkExport(want.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NetworkExport(network.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("NetworkExport after removal error = %v, want not found", err)
	}
}

func TestNetworkExportIsUniquePerNetworkAndCascadesOnDestroy(t *testing.T) {
	store := New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	first := domain.NetworkExport{ID: "one", NetworkID: network.ID, HostInterface: "vmxone", NetworkInterface: "vmeone", HostMAC: "02:00:00:00:00:01", MTU: 1500, DesiredState: domain.ExportHidden, OperationState: domain.ExportReady}
	if err := store.AddNetworkExport(first); err != nil {
		t.Fatal(err)
	}
	second := first
	second.ID, second.HostInterface, second.NetworkInterface, second.HostMAC = "two", "vmxtwo", "vmetwo", "02:00:00:00:00:02"
	if err := store.AddNetworkExport(second); err == nil {
		t.Fatal("second export for one network succeeded")
	}
	if _, err := store.RemoveNetwork(network.Name); err != nil {
		t.Fatal(err)
	}
	if exports, err := store.ListNetworkExports(); err != nil || len(exports) != 0 {
		t.Fatalf("exports after network destroy = %#v, %v", exports, err)
	}
}

func TestVisibleNetworkExportBlocksNetworkDestroy(t *testing.T) {
	store := New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	export := domain.NetworkExport{ID: "export-id", NetworkID: network.ID, HostInterface: "vmxexport", NetworkInterface: "vmeexport", HostMAC: "02:00:00:00:00:01", MTU: 1500, DesiredState: domain.ExportVisible, OperationState: domain.ExportReady}
	if err := store.AddNetworkExport(export); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemoveNetwork(network.Name); !errors.Is(err, ErrNetworkInUse) || !strings.Contains(err.Error(), "vm network hide provisioning") {
		t.Fatalf("RemoveNetwork error = %v, want visible export guidance", err)
	}
}

func TestGooseAdoptsLegacyVersionOneState(t *testing.T) {
	dir := t.TempDir()
	db, err := openDatabase(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := migrationFiles.ReadFile("migrations/00001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.Split(string(baseline), "-- +goose Down")[0]
	up = strings.Replace(up, "DROP TABLE IF EXISTS schema_migrations;", "", 1)
	if _, err := db.Exec(up); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations VALUES (1, '2026-08-14T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO networks VALUES ('network-id', 'lab', 'vmbr0', 1500, '2026-08-14T00:00:00Z', '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO machines VALUES (
'machine-id', 'node', '', '', 'x86_64', '', '', '', '', '', 1, 512,
'lab', '02:00:00:00:00:01', '10.0.0.2/24', 0, 0, 3, 'vm', 'stopped',
'2026-08-14T00:00:00Z', '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO machines VALUES (
'default-machine', 'default-node', '', '', 'x86_64', '', '', '', '', '', 1, 512,
'default', '02:00:00:00:00:02', '', 0, 0, 4, 'vm', 'stopped',
'2026-08-14T00:00:00Z', '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO machine_runtimes VALUES (
'machine-id', '/pid', '/qmp', '/log', 'tap0', 'boot', '', '', 123)`); err != nil {
		t.Fatal(err)
	}
	if err := initializeSchema(db); err != nil {
		t.Fatal(err)
	}
	var networkID, mac string
	if err := db.QueryRow(`SELECT network_id, mac FROM machine_nics WHERE machine_id = 'machine-id'`).Scan(&networkID, &mac); err != nil {
		t.Fatal(err)
	}
	if networkID != "network-id" || mac != "02:00:00:00:00:01" {
		t.Fatalf("migrated NIC = %q %q", networkID, mac)
	}
	var tap string
	if err := db.QueryRow(`SELECT tap FROM machine_runtime_nics WHERE machine_id = 'machine-id'`).Scan(&tap); err != nil {
		t.Fatal(err)
	}
	if tap != "tap0" {
		t.Fatalf("migrated runtime TAP = %q", tap)
	}
	var defaultNetworkID string
	if err := db.QueryRow(`SELECT network_id FROM machine_nics WHERE machine_id = 'default-machine'`).Scan(&defaultNetworkID); err != nil {
		t.Fatal(err)
	}
	if defaultNetworkID == "" {
		t.Fatal("legacy default NIC did not receive a canonical network ID")
	}
	networks, err := listNetworks(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(networks) != 2 || networks[1].Name != "default" && networks[0].Name != "default" {
		t.Fatalf("migrated networks = %#v", networks)
	}
	var legacy int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).Scan(&legacy); err != nil {
		t.Fatal(err)
	}
	if legacy != 0 {
		t.Fatal("legacy migration table remains after Goose adoption")
	}
}

func TestMachineConstraintsRetainSentinelErrors(t *testing.T) {
	store := New(t.TempDir())
	first := domain.Machine{ID: "one", Name: "one", NICs: []domain.MachineNIC{{NetworkName: "lab", MAC: "02:00:00:00:00:01"}}, VsockCID: 42, State: domain.MachineStopped}
	if err := store.Add(first); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		machine domain.Machine
		want    error
	}{
		{name: "name", machine: domain.Machine{ID: "two", Name: "one"}, want: ErrNameExists},
		{name: "cid", machine: domain.Machine{ID: "two", Name: "two", VsockCID: 42}, want: ErrCIDExists},
		{name: "mac", machine: domain.Machine{ID: "two", Name: "two", NICs: []domain.MachineNIC{{NetworkName: "lab", MAC: first.NICs[0].MAC}}}, want: ErrMACExists},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := store.Add(test.machine); !errors.Is(err, test.want) {
				t.Fatalf("Add() error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestConcurrentStoresSerializeDuplicateMachineNames(t *testing.T) {
	dir := t.TempDir()
	const count = 8
	errorsByWriter := make(chan error, count)
	var ready sync.WaitGroup
	ready.Add(count)
	start := make(chan struct{})
	for index := 0; index < count; index++ {
		go func(index int) {
			ready.Done()
			<-start
			store := New(dir)
			defer store.Close()
			errorsByWriter <- store.Add(domain.Machine{ID: string(rune('a' + index)), Name: "node", State: domain.MachineStopped})
		}(index)
	}
	ready.Wait()
	close(start)
	var succeeded, duplicates int
	for index := 0; index < count; index++ {
		err := <-errorsByWriter
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrNameExists):
			duplicates++
		default:
			t.Fatalf("concurrent Add error = %v", err)
		}
	}
	if succeeded != 1 || duplicates != count-1 {
		t.Fatalf("succeeded = %d, duplicates = %d", succeeded, duplicates)
	}
}

func assertJSONEqual(t *testing.T, got, want any) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("round trip mismatch:\n got %s\nwant %s", gotJSON, wantJSON)
	}
}

func TestLoadInvalidatesObservationFromPriorBoot(t *testing.T) {
	store := New(t.TempDir())
	observation := &domain.ProbeObservation{Kind: "health", Status: domain.ProbeHealthy, BootID: "old"}
	machine := domain.Machine{ID: "id", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{BootID: "new"}, HealthObservation: observation}
	if err := store.Add(machine); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.HealthObservation != nil {
		t.Fatalf("stale observation survived: %#v", loaded.HealthObservation)
	}
}

func TestStoreRejectsDuplicateNames(t *testing.T) {
	store := New(t.TempDir())
	if err := store.Add(domain.Machine{ID: "1", Name: "node"}); err != nil {
		t.Fatal(err)
	}
	err := store.Add(domain.Machine{ID: "2", Name: "node"})
	if !errors.Is(err, ErrNameExists) {
		t.Fatalf("Add duplicate error = %v", err)
	}
}

func TestStorePreservesAmbiguousMatches(t *testing.T) {
	store := New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "aa000000-0000-4000-8000-000000000000", Name: "one"},
		{ID: "ab000000-0000-4000-8000-000000000000", Name: "two"},
	} {
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.Resolve("a")
	var ambiguous *identifier.AmbiguousError
	if !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 {
		t.Fatalf("Resolve(a) error = %#v", err)
	}
}

func TestCloneCopiesDefinitionWithNewIdentity(t *testing.T) {
	store := New(t.TempDir())
	source := domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000000", Name: "source", Image: "ubuntu", CPUs: 4, State: domain.MachineStopped,
		ConfigDrivePath: "/machines/source/config-drive.img", Env: map[string]string{"ROLE": "worker"},
		NICs: []domain.MachineNIC{
			{NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:11", IP: "10.0.0.2/24"},
			{NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:12", IP: "10.1.0.2/24"},
		},
	}
	if err := store.Add(source); err != nil {
		t.Fatal(err)
	}
	clone, err := store.Clone("aa", domain.Machine{
		ID: "bb000000-0000-4000-8000-000000000000", Name: "copy",
		ConfigDrivePath: "/machines/copy/config-drive.img", CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if clone.Image != "ubuntu" || clone.CPUs != 4 || clone.State != domain.MachineStopped || clone.Name != "copy" {
		t.Fatalf("unexpected clone: %#v", clone)
	}
	if len(clone.NICs) != 2 || clone.NICs[0].IP != source.NICs[0].IP || clone.NICs[0].MAC == source.NICs[0].MAC || clone.NICs[1].MAC == source.NICs[1].MAC {
		t.Fatalf("clone NIC identities = %#v", clone.NICs)
	}
	if clone.ConfigDrivePath != "/machines/copy/config-drive.img" || clone.Env["ROLE"] != "worker" {
		t.Fatalf("clone guest environment = %#v, drive = %q", clone.Env, clone.ConfigDrivePath)
	}
}

func TestNetworkCannotBeRemovedWhileReferenced(t *testing.T) {
	store := New(t.TempDir())
	network := domain.Network{ID: "aa000000-0000-4000-8000-000000000000", Name: "cluster", Bridge: "vmbaa", MTU: 9000}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(domain.Machine{ID: "machine", Name: "node", NICs: []domain.MachineNIC{{NetworkID: network.ID, NetworkName: "cluster"}}, State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemoveNetwork("aa"); !errors.Is(err, ErrNetworkInUse) {
		t.Fatalf("RemoveNetwork error = %v, want ErrNetworkInUse", err)
	}
}

func TestImageTagCanBeRebuiltAndResolved(t *testing.T) {
	store := New(t.TempDir())
	if err := store.AddImage(domain.Image{ID: "old", Tag: "demo/base", DiskPath: "/old"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddImage(domain.Image{ID: "new", Tag: "demo/base", DiskPath: "/new"}); err != nil {
		t.Fatal(err)
	}
	image, err := store.ResolveImage("demo/base")
	if err != nil {
		t.Fatal(err)
	}
	if image.ID != "new" || image.DiskPath != "/new" {
		t.Fatalf("resolved stale image: %#v", image)
	}
	images, err := store.ListImages()
	if err != nil || len(images) != 2 || images[0].Version != 1 || images[1].Version != 2 {
		t.Fatalf("ListImages = %#v, %v", images, err)
	}
}

func TestPublishedImageVersionsAreImmutableAndMachinesStayPinned(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	source := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(source, []byte("version one"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := store.PublishImage(domain.Image{
		ID: "11111111-1111-4111-8111-111111111111", Tag: "demo/base",
		DiskPath: source, Format: "qcow2", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(domain.Machine{ID: "machine-id", Name: "node", Image: "demo/base", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("version two"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := store.PublishImage(domain.Image{
		ID: "22222222-2222-4222-8222-222222222222", Tag: "demo/base",
		DiskPath: source, Format: "qcow2", CreatedAt: time.Now().UTC().Add(time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.Version != 1 || second.Version != 2 || first.Hash == second.Hash || first.DiskPath == second.DiskPath {
		t.Fatalf("published versions = %#v, %#v", first, second)
	}
	data, err := os.ReadFile(first.DiskPath)
	if err != nil || string(data) != "version one" {
		t.Fatalf("first immutable artifact = %q, %v", data, err)
	}
	machine, err := store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if machine.BackingImageID != first.ID || machine.BackingImageHash != first.Hash {
		t.Fatalf("machine backing version changed: %#v", machine)
	}
	latest, err := store.ResolveImage("demo/base")
	if err != nil || latest.ID != second.ID {
		t.Fatalf("latest image = %#v, %v", latest, err)
	}
	removed, err := store.RemoveImage(second.Hash)
	if err != nil || len(removed) != 1 || removed[0].ID != second.ID {
		t.Fatalf("remove latest by hash = %#v, %v", removed, err)
	}
	latest, err = store.ResolveImage("demo/base")
	if err != nil || latest.ID != first.ID {
		t.Fatalf("retagged latest image = %#v, %v", latest, err)
	}
	if _, err := store.RemoveImage("demo/base"); !errors.Is(err, ErrImageInUse) {
		t.Fatalf("remove referenced name error = %v, want ErrImageInUse", err)
	}
}

func TestIdenticalPublishedVersionsShareContentAddressedArtifact(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	source := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(source, []byte("identical image"), 0o600); err != nil {
		t.Fatal(err)
	}
	metadata := domain.Image{Tag: "demo/base", DiskPath: source, Format: "qcow2", Arch: "x86_64", CPUs: 2, MemoryMiB: 2048}
	first := metadata
	first.ID, first.CreatedAt = "first-version", time.Now().UTC()
	first, err := store.PublishImage(first)
	if err != nil {
		t.Fatal(err)
	}
	second := metadata
	second.ID, second.CreatedAt = "second-version", time.Now().UTC().Add(time.Second)
	second, err = store.PublishImage(second)
	if err != nil {
		t.Fatal(err)
	}
	if first.Hash != second.Hash || first.DiskPath != second.DiskPath {
		t.Fatalf("identical versions did not share artifact: %#v, %#v", first, second)
	}
	if first.Version != 1 || second.Version != 2 {
		t.Fatalf("versions = %d, %d", first.Version, second.Version)
	}
	removed, err := store.RemoveImage(first.Hash)
	if err != nil || len(removed) != 2 {
		t.Fatalf("RemoveImage(hash) = %#v, %v", removed, err)
	}
	if images, err := store.ListImages(); err != nil || len(images) != 0 {
		t.Fatalf("remaining images = %#v, %v", images, err)
	}
}

func TestHashDeletionRemovesEveryNameVersionSharingArtifact(t *testing.T) {
	store := New(t.TempDir())
	source := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(source, []byte("shared"), 0o600); err != nil {
		t.Fatal(err)
	}
	first, err := store.PublishImage(domain.Image{ID: "first", Tag: "one", DiskPath: source, Format: "raw", Arch: "x86_64", CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.PublishImage(domain.Image{ID: "second", Tag: "two", DiskPath: source, Format: "raw", Arch: "x86_64", CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if first.Hash != second.Hash {
		t.Fatalf("shared artifact hashes = %q, %q", first.Hash, second.Hash)
	}
	removed, err := store.RemoveImage(first.Hash)
	if err != nil || len(removed) != 2 {
		t.Fatalf("RemoveImage(hash) = %#v, %v", removed, err)
	}
	if images, err := store.ListImages(); err != nil || len(images) != 0 {
		t.Fatalf("remaining images = %#v, %v", images, err)
	}
}

func TestManagedImageDriftIsDetected(t *testing.T) {
	store := New(t.TempDir())
	source := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(source, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	image, err := store.PublishImage(domain.Image{
		ID: "33333333-3333-4333-8333-333333333333", Tag: "base",
		DiskPath: source, Format: "raw", CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(image.DiskPath, []byte("changed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.VerifyImage(image); err == nil || !strings.Contains(err.Error(), "failed integrity verification") {
		t.Fatalf("VerifyImage error = %v", err)
	}
}

func TestConcurrentMachineRegistrationAndImageDeletionPreserveReferences(t *testing.T) {
	for iteration := 0; iteration < 20; iteration++ {
		store := New(t.TempDir())
		image := domain.Image{
			ID: fmt.Sprintf("image-%d", iteration), Tag: "base",
			Hash: fmt.Sprintf("hash-%d", iteration), DiskPath: "/base.qcow2",
			CreatedAt: time.Now().UTC(),
		}
		if err := store.AddImage(image); err != nil {
			t.Fatal(err)
		}
		resolved, err := store.ResolveImage("base")
		if err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var addErr, removeErr error
		var wait sync.WaitGroup
		wait.Add(2)
		go func() {
			defer wait.Done()
			<-start
			addErr = store.Add(domain.Machine{
				ID: fmt.Sprintf("machine-%d", iteration), Name: "node", Image: "base",
				BackingImageID: resolved.ID, BackingImageHash: resolved.Hash,
				State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
			})
		}()
		go func() {
			defer wait.Done()
			<-start
			_, removeErr = store.RemoveImage("base")
		}()
		close(start)
		wait.Wait()

		if addErr == nil {
			if !errors.Is(removeErr, ErrImageInUse) {
				t.Fatalf("iteration %d: registered machine with delete error %v", iteration, removeErr)
			}
			if _, err := store.ResolveImage("base"); err != nil {
				t.Fatalf("iteration %d: registered machine lost image: %v", iteration, err)
			}
		} else {
			if removeErr != nil {
				t.Fatalf("iteration %d: add error %v and delete error %v", iteration, addErr, removeErr)
			}
			if machines, err := store.List(); err != nil || len(machines) != 0 {
				t.Fatalf("iteration %d: failed registration persisted machine %#v, %v", iteration, machines, err)
			}
		}
	}
}

func TestReconcileRuntimesOnlyClearsMatchingSnapshot(t *testing.T) {
	store := New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "stale", Name: "stale", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/run/stale.pid"}},
		{ID: "restarted", Name: "restarted", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/run/new.pid"}},
	} {
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	reconciled, err := store.ReconcileRuntimes(map[string]string{
		"stale": "/run/stale.pid", "restarted": "/run/old.pid",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(reconciled) != 1 || reconciled[0].ID != "stale" {
		t.Fatalf("reconciled = %#v", reconciled)
	}
	stale, err := store.Resolve("stale")
	if err != nil || stale.State != domain.MachineStopped || stale.Runtime != nil {
		t.Fatalf("stale machine = %#v, %v", stale, err)
	}
	restarted, err := store.Resolve("restarted")
	if err != nil || restarted.State != domain.MachineRunning || restarted.Runtime == nil {
		t.Fatalf("restarted machine = %#v, %v", restarted, err)
	}
}
