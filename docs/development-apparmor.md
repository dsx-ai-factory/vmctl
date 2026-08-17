# Development AppArmor setup

Ubuntu 24.04 and newer mediate unprivileged user-namespace creation through
AppArmor. `vm` needs such namespaces to create isolated rootless L2 runtimes
for managed networks, so an unprofiled checkout-local `build/bin/vm` exits
before a managed network can start.

Run this from anywhere inside the repository:

```sh
just setup-dev
```

The recipe builds the CLI, derives the repository root with Just's
`justfile_directory()` function, and generates `/etc/apparmor.d/vm-dev` with an
attachment for that exact absolute `build/bin/vm` path. It then reloads the
profile. Rebuilding the binary at the same path requires no policy update.

This is a development-only trust decision. `build/bin/vm` is writable by the
developer, and any executable placed at that exact path receives the `userns`
exemption. The generated policy does not use a home-directory glob, does not
disable Ubuntu's system-wide restriction, and does not install or invoke a
second `vm` binary.

Moving the checkout changes the executable path. Rerun `just setup-dev` from
the new checkout to replace the generated `vm-dev` profile attachment. The
root-owned production profile for `/usr/local/bin/vm` is independent and
unchanged.
