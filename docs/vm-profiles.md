# VM profile suites

VM profile suites are Go executables that distribute related, ready-to-build
VM roles. A suite embeds declarative defaults and complete Packer build
directories; it does not contain completed VM disks and never creates runtime
resources itself.

Install a suite as `vm-profile-<suite>` on `PATH`. Profiles use qualified names:

```sh
go install ./examples/vm-profile-network-services
vm profile list
vm profile inspect network-services/dhcp-server
vm profile build network-services/dhcp-server
vm run --name dhcp --profile network-services/dhcp-server
```

Profile builds are explicit. Each successful build publishes the configured
image name as its next immutable version. VM creation resolves the latest
version and pins its hash. If the installed profile definition or embedded
build context changes, new profile-backed VMs require another explicit build;
existing VMs remain startable without the plugin.

## Authoring a suite

A suite has one metadata/defaults file and one directory per profile:

```text
profiles/
  defaults.yaml
  dhcp-server/
    profile.yaml
    image/
      Image.pkr.hcl
      scripts/
```

`defaults.yaml` names the suite and may supply shared VM defaults. A profile
selects a stable image name, its embedded build directory, and overrides:

```yaml
name: dhcp-server
description: DHCP service appliance
image:
  name: profile/network-services/dhcp-server
  build: image
defaults:
  cpus: 2
  memory_mib: 2048
  nics:
    - role: service
  environment:
    LOG_LEVEL: info
```

The Go entrypoint embeds and serves the directory:

```go
package main

import (
    "embed"

    "github.com/awrenn/vm/pkg/profile"
)

//go:embed profiles
var profiles embed.FS

func main() {
    profile.ServeEmbedded(profiles, "profiles")
}
```

The helper validates strict YAML, names, build entrypoints, defaults, and
stable definition/build digests before serving the suite. The CLI strictly
extracts regular files and directories into temporary owner-only state and
passes that directory through its normal image-builder interface.

Resolution order is platform defaults, suite defaults, selected profile
defaults, then explicit CLI or stack values. Profiles may declare logical NIC
roles, but callers provide deployment-specific network names. NIC roles are
ordered. Trailing roles may set `optional: true`; callers may omit those roles,
but must provide every required role and may not exceed the declared list.
Secrets and host environment values belong in CLI or stack input, not reusable
profile YAML.

The suite executable protocol is versioned and read-only:

```text
catalog
describe <profile>
build-context <profile>
```

Ordinary users should use the `vm profile` commands rather than invoking these
protocol operations directly.

Protocol version 1 uses strict JSON for catalog and description responses and
a deterministic POSIX tar stream for build contexts. The CLI accepts at most
64 MiB total, 4,096 entries, and 16 MiB per regular file. It rejects absolute
or traversing paths, links, devices, duplicate entries, digest mismatches, and
unexpected trailing data before invoking the image builder. Extracted files
and directories are owner-only.

Suites are discovered as `vm-profile-*` executables on `PATH`. Duplicate suite
names fail closed. The compatibility-only `vm profiles` alias and legacy
single-profile executable response remain accepted, but new suites should use
qualified names and `profile.ServeEmbedded`. The built-in `default` and
`aarch64-nic` presets remain available while older callers migrate.

Installed suite executables and embedded Packer recipes are trusted code and
build input. The read-only protocol prevents a suite from receiving access to
`vm` state, but it does not sandbox an untrusted executable or recipe. Profile
YAML therefore carries reusable, non-secret defaults only; deployment secrets
and host-derived values stay in explicit CLI or stack configuration.

The [`examples/behavioral-dpu`](../examples/behavioral-dpu) stack demonstrates
how profiles and deployment configuration divide responsibility for a
multi-NIC appliance. The DPU profile owns OVS and expects ordered host-facing
and fabric roles, plus an optional trailing admin role for NICo DHCP/PXE
bootstrap. The stack owns the network names, stable MAC addresses, and runtime
values used by the guest to map those MACs to their appliance roles.
