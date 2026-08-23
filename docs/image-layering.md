# QCOW image layers

`vm` builds and transfers immutable QCOW chains with a Docker-like name and
registry workflow. A build either creates a root image or creates one writable
QCOW layer whose backing file is an existing managed image:

```sh
vm build -t system/base ./base
vm build -t applications/web --from system/base ./web
```

`--from` accepts the same exact image name, full SHA-256 hash, or unique hash
prefix as other image commands. The selected parent is resolved once before
Packer starts. It must be a state-owned QCOW2 artifact with an intact complete
parent chain and the same architecture as the child.

Stack image builds remain scratch builds in format 0.1. Layer selection is a
CLI build capability; this contract does not add or change any stack YAML
field.

## Packer contract

Packer remains the image authoring backend. A child-aware `Image.pkr.hcl`
declares the values supplied by `vm` and configures the QEMU builder to use the
selected disk as a backing file:

```hcl
variable "vm_parent_url" {
  type = string
}

variable "vm_parent_checksum" {
  type = string
}

variable "vm_parent_virtual_size_bytes" {
  type = string
}

source "qemu" "child" {
  iso_url          = var.vm_parent_url
  iso_checksum     = var.vm_parent_checksum
  disk_image       = true
  format           = "qcow2"
  use_backing_file = true
  disk_size        = "12G"
  skip_compaction  = true

  # accelerator, communicator, SSH, shutdown, and output settings omitted
}
```

The checksum covers the exact parent file presented to Packer. For a parent
that is itself layered, `vm` prepares a temporary self-resolving copy of its
top QCOW header so Packer's cache cannot disconnect the lower chain. After the
build, `vm` verifies that Packer used that exact file and rewrites only the
child QCOW backing-file header to the canonical state-relative reference. It
does not calculate a filesystem diff, copy changed files, or flatten the disk.
QCOW2 owns allocation and capture of sectors written by the build VM.

A scratch template continues to use its own installation media and must
produce a standalone disk. A scratch build that returns a disk with a backing
file is rejected; a `--from` build that returns a standalone disk or a disk
backed by anything other than the selected parent is also rejected.

## Virtual and guest disk sizes

The QCOW virtual size is read from the disk header and stored independently
from the layer file's byte length. A child may increase virtual capacity by any
amount supported by QCOW and the host. It may not report a virtual size smaller
than its parent.

`vm` deliberately does not interpret or mutate partition tables, ext
superblocks, LVM metadata, or other guest filesystem structures. Increasing
`disk_size` changes virtual block-device capacity; the Packer provisioning in
the child build is responsible for growing or otherwise updating every guest
disk structure that should consume that capacity. A guest may also leave some
new capacity unallocated intentionally.

## Identity, storage, and retention

Identity version 3 covers the layer content digest, parent hash, virtual size,
format, architecture, runtime defaults, SSH user, and probe registration. It
continues to exclude local names, version counters, timestamps, paths, and
database IDs. Existing identity-version-2 artifacts are valid roots and retain
their existing hashes. Migrated identity-version-1 records remain locally
readable but must be rebuilt before they can be selected as a layered parent.

Each immutable artifact row records at most one parent hash. The restrictive
self-reference retains an ancestor while any child exists, even if every local
name for that ancestor has been deleted. Removing a top layer reclaims
unreferenced leaves and then walks toward the root until it reaches a named,
machine-pinned, or child-referenced artifact. A machine pins its selected top
version; startup verifies every stored layer in the resulting root-to-top
chain.

State-owned paths use one sibling directory per artifact hash. A child backing
header therefore has the portable form:

```text
../<parent-sha256-without-prefix>/disk.qcow2
```

This relative layout is preserved by local import/export and registry pull.

## Transfer model

The `vm.image/v2` local bundle begins with a strict bounded `manifest.json`,
followed by one deterministic layer entry for every artifact in root-to-top
order. The manifest records the ordered hashes, parent edges, virtual sizes,
functional metadata, exact payload sizes, and content digests. Import verifies
the entire envelope and each QCOW backing reference before it publishes any
local name.

An OCI push emits one standard gzip/tar OCI layer per QCOW artifact. Its
portable chain manifest is stored in the OCI config under neutral `io.vm.*`
labels. Push and pull use four concurrent registry jobs, so existing registry
blobs are de-duplicated and missing layers can transfer in parallel. Pull
validates descriptor digests, config DiffIDs, chain order, artifact identities,
and disk content before local publication.

New metadata never includes an author field, host username, state path, Packer
cache path, or build checkout path. Older single-layer `.vmi` and OCI objects
remain pull-compatible; new exports and pushes use the version-2 chain format.
