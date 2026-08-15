# Guest environment configuration

Stack-managed machines may carry literal runtime configuration independently
of their image:

```yaml
vms:
  dhcp-server:
    image: example/dhcp
    env:
      DHCP_CIDR: 10.0.0.0/8
      LEASE_TIME: 12h
```

`vm stack up` persists this map with the machine and creates a 2 MiB read-only
VFAT NoCloud seed labeled `CIDATA`. On the machine's first cloud-init boot, the
seed writes the values to `/etc/vm/environment`, owned by root with mode `0600`.
Assignments are sorted by name and encoded for a POSIX shell:

```sh
DHCP_CIDR='10.0.0.0/8'
LEASE_TIME='12h'
```

After writing the file, cloud-init invokes
`/usr/local/libexec/vm-first-boot` when that executable exists. Images opt into
the contract by installing this hook and sourcing the environment file:

```sh
#!/bin/sh
set -eu
. /etc/vm/environment
```

The hook should validate application-specific values, render complete
configuration files deterministically, and fail nonzero on invalid input. An
image that registers a cloud-init readiness probe may print its configured
success or failure marker from the hook so dependent stack machines do not
start before configuration succeeds. The
[simple-PXE DHCP image](../examples/simple-pxe/dhcp-server/Image.pkr.hcl) is the
reference implementation.

Environment names match `[A-Za-z_][A-Za-z0-9_]*`. YAML values must be explicit
strings; booleans and numbers are rejected rather than coerced. NUL, carriage
return, and newline characters are rejected. A machine may have at most 256
variables and 64 KiB of encoded environment data.

These values are ordinary plaintext configuration. They are visible in stack
YAML, SQLite state, `vm inspect`, the machine-owned seed image, and the guest
file. They must not contain passwords, tokens, private keys, or other secrets.
Protected inputs and secret references are a separate planned capability.

The initial lifecycle is immutable and first-boot-oriented. The environment
file and any configuration rendered from it remain on the guest disk across
restarts. Changing `env` for an existing stack machine fails with instructions
to run `vm stack down` and recreate it; `vm` does not mutate a running guest or
rerun cloud-init. Cloning a stopped configured machine generates a distinct
seed with the clone's instance ID and the same values.
