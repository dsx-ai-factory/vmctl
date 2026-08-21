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

The profile requires AppArmor policy ABI 4.0 and retains its `userns` rule on
Ubuntu 24.04 and newer. Ubuntu 22.04 provides AppArmor ABI 3.0, whose parser
does not understand that rule and whose default policy does not require this
exemption. On those hosts the recipe skips the profile and removes a stale
recipe-owned `/etc/apparmor.d/vm-dev` left by an earlier failed setup. It does
not downgrade the policy to ABI 3.0. If user-namespace mediation is enabled but
ABI 4.0 is missing, the recipe reports the inconsistent AppArmor installation
and asks the operator to reinstall the package.

This is a development-only trust decision. `build/bin/vm` is writable by the
developer, and any executable placed at that exact path receives the `userns`
exemption. The generated policy does not use a home-directory glob, does not
disable Ubuntu's system-wide restriction, and does not install or invoke a
second `vm` binary.

Moving the checkout changes the executable path. Rerun `just setup-dev` from
the new checkout to replace the generated `vm-dev` profile attachment. The
root-owned production profile for `/usr/local/bin/vm` is independent and
unchanged.
