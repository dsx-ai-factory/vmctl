#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
set -eu
cloud-init status --wait
# The child owns integration only; retain the exact shared first-boot program.
test ! -e /usr/local/libexec/nico-netris-base-first-boot
install -m 0755 /usr/local/libexec/vm-first-boot /usr/local/libexec/nico-netris-base-first-boot
install -d -m 0755 /usr/share/nico-netris/startup
install -m 0644 /tmp/shared/*.py /usr/share/nico-netris/startup/
install -m 0755 /tmp/startup.py /usr/local/libexec/nico-netris-startup.py
install -m 0755 /tmp/check-ready.py /usr/local/libexec/nico-netris-check-ready.py
install -m 0755 /tmp/configure-runtime.sh /usr/local/libexec/nico-netris-configure-runtime
install -m 0755 /tmp/prepare-control-plane.sh /usr/local/libexec/nico-netris-prepare-control-plane
install -m 0755 /tmp/first-boot.sh /usr/local/libexec/vm-first-boot
# Run example networking/identity in the existing early service, not only in
# cloud-final after MicroK8s has already discovered transient host addresses.
install -d -m 0755 /etc/systemd/system/vm-nico-configure-runtime.service.d
cat > /etc/systemd/system/vm-nico-configure-runtime.service.d/50-netris.conf <<'UNIT'
[Service]
ExecStart=
ExecStart=/usr/local/libexec/nico-netris-configure-runtime
TimeoutStartSec=240
UNIT
for service in snap.microk8s.daemon-kubelite snap.microk8s.daemon-apiserver-kicker; do
  install -d -m 0755 "/etc/systemd/system/$service.service.d"
  cat > "/etc/systemd/system/$service.service.d/50-netris-identity.conf" <<'UNIT'
[Unit]
Requires=vm-nico-configure-runtime.service
After=vm-nico-configure-runtime.service
UNIT
done
systemctl daemon-reload
# The build guest must not carry completion state into a new deployment.
rm -f /var/lib/vm/nico-initialized /var/lib/vm/nico-local-control-plane-prepared \
  /var/lib/vm/nico-local-provisioned /var/lib/vm/nico-configuration-pending
/usr/local/libexec/vm-nico-prepare-certificate-refresh
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
