# Rootless network prototype

The prototype validates the kernel primitives needed to replace privileged
host bridges with a per-user network namespace:

- an unprivileged user and network namespace;
- a Linux bridge and TAP created with namespace-local `CAP_NET_ADMIN`;
- L2 delivery between isolated endpoints on that bridge; and
- an unprivileged KVM QEMU process attached to the TAP.

Run it on Ubuntu with:

```sh
./hack/rootless-network-prototype.sh
```

Ubuntu 24.04 and newer mediate unprivileged user namespaces with AppArmor. To
avoid installing policy during this experiment, the script enters the existing
unconfined `podman` profile. This is strictly a prototype mechanism. A shipped
`vmd` executable will require its own installed AppArmor profile containing the
`userns,` permission.

The prototype deliberately does not use vsock. The host must grant the user
read/write access to both `/dev/kvm` and `/dev/vhost-vsock`; the latter was not
accessible on the development host even though the original `vm doctor` only
checked that the device existed. Device authorization and an access-aware
doctor check are separate follow-up work.
