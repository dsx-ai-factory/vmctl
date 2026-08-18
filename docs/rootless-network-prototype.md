# Rootless network substrate prototype

This historical developer probe validates the kernel primitives used by the
current rootless runtime. Normal development and acceptance use the
repository-built `vm` CLI; this script is not an alternate VM launch or
operator setup path.

The probe exercises:

- an unprivileged user and network namespace;
- a Linux bridge and TAP created with namespace-local `CAP_NET_ADMIN`;
- L2 delivery between isolated endpoints on that bridge; and
- an unprivileged KVM QEMU process attached to the TAP.

Run it on Ubuntu with:

```sh
./hack/rootless-network-prototype.sh
```

Ubuntu 24.04 and newer mediate unprivileged user namespaces with AppArmor. To
avoid installing policy for this isolated probe, the script enters the existing
`podman` profile. The shipped and checkout-local `vm` paths use their own
executable-specific policies; see [host setup](host-setup.md) and
[development AppArmor](development-apparmor.md).

The probe deliberately does not use vsock. The production runtime requires
read/write access to both `/dev/kvm` and `/dev/vhost-vsock`; `vm doctor`
validates that access, and `vm host setup` owns the supported udev/module/ACL
configuration. The script invokes QEMU directly only to test the low-level
substrate and must not be used to bypass CLI-managed VM workflows.
