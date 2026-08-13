# Implementation status

Updated 2026-08-13.

## Outcome

The first implementation is ready for host integration testing. The Go code,
state model, backend command construction, QMP protocol, networking boundary,
Packer manifest handling, shell transport, completion, profiles, and v0
contract all have automated coverage. The four real VMs have not been booted on
this workstation because QEMU, `qemu-img`, Packer, and `passt` are not installed.

This means the implementation milestone is complete, but hardware acceptance
remains open until `v0/run.sh` succeeds and `vm shell workload` reaches the
PXE-installed guest.

## Implemented

- Direct QEMU process launch and QMP start/stop/freeze/unfreeze lifecycle.
- Atomic JSON state replacement with a process lock.
- Machine, image, and flat-L2 network catalogs.
- Exact name/UUID lookup and unique Docker-style UUID prefix matching, including
  useful ambiguity output.
- Machine create, list, independent-disk clone, destroy, run, and lifecycle
  commands.
- Docker-shaped `vm build -t ... -f ... <context>` backed by Packer manifests.
- Raw or qcow2 build artifacts converted into per-machine qcow2 overlays.
- Pure L2 Linux bridges and per-machine TAPs with stable MACs and explicit MTU.
- `--allow-egress` as a second `passt` NIC, distinct from the private bridge.
- Privilege separation through a narrowly validated `vm-netd` command.
- Managed Ed25519 identity, virtio-vsock SSH proxy, known hosts, `vm shell`, and
  SSH-banner `--wait-ready` behavior.
- Bash, zsh, and fish completion, including machine UUIDs, image tags, network
  names, and built-in profiles.
- Go-authored executable hardware profiles with architecture, QEMU machine,
  CPU, NIC, firmware, CPU-count, and memory defaults.
- Four Packer entrypoints and an eight-command Ubuntu 26.04 PXE demonstration.

## Verification completed

- `go test -race ./...`
- `go vet ./...`
- Production builds for `vm` and `vm-netd`.
- Build of the example `vm-profile-smartnic` plugin.
- A process-boundary profile discovery and persistence smoke test.
- OpenSSH parsing of the generated managed private key.
- `sh -n v0/run.sh` and an automated four-build/four-run count.
- Packer 1.14.3 `fmt` and `validate -syntax-only` for all four HCL entrypoints.
- Checksum verification for the temporary official Packer validation binary.
- `git diff --check` and a clean worktree after each logical commit.

`vm doctor` currently confirms Linux, KVM, vhost-vsock, SSH, `ip`, `sudo`, and
the sibling `vm-netd` binary. It correctly reports the absent QEMU executable
and `qemu-img` as required failures, and Packer and `passt` as unavailable
optional capabilities. Packer becomes required when invoking `vm build`; `passt`
becomes required when using `--allow-egress`.

## Host-integration gate

After installing the missing host tools:

```sh
go install ./cmd/vm ./cmd/vm-netd
vm doctor
./v0/run.sh
vm shell workload
```

Successful acceptance means all four runs remain detached, the blank workload
PXE boots, autoinstalls the `ubuntu-server-minimal` source, reboots from disk,
and exposes SSH only through the managed vsock path.

## Known follow-up work

- Split the state owner into the planned per-user `vmd` with a versioned local
  API. The current file lock is safe for local commands but is not the final
  daemon architecture.
- Reconcile durable state against QEMU processes after host or CLI crashes.
- Implement `--attach`; detached operation is complete, but the explicit
  foreground console mode currently returns an unsupported error.
- Generalize `--ip` into guest configuration injection. The v0 service IPs are
  intentionally baked into their build files; `--ip` is persisted and checked
  by the CLI but is not yet applied to arbitrary images.
- Add QEMU Guest Agent support for richer readiness and shutdown diagnostics.
- Discover and validate architecture-specific firmware automatically. External
  profiles can already supply firmware paths.
- Run and debug the real PXE flow on a host with the missing dependencies. In
  particular, validate the distro's virtio PXE ROM, `socat` AF_VSOCK support,
  NIC predictable names, and Ubuntu installer reboot behavior.
- Decide whether to internalize or replace QEMU image operations, Packer, and
  `passt`; each is behind a narrow interface to preserve that option.
