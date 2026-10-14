#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run as root in the infrastructure VM after copying provisioning artifacts.
set -euo pipefail
artifacts=${1:?Usage: install-provisioning-services.sh ARTIFACT_DIRECTORY}
for file in bmc-proxy dpu.bfb dpu-installer-template.img; do
  [[ -s $artifacts/$file ]] || { printf 'Missing provisioning artifact: %s/%s\n' "$artifacts" "$file" >&2; exit 1; }
done
ip link show nico-vm-oob >/dev/null
install -d /var/lib/dpf/firmware /var/lib/dpf/registry /usr/local/libexec \
  /usr/share/nico-local/boot-artifacts
install -m 0755 "$artifacts/bmc-proxy" /usr/local/libexec/dpf-bmc-proxy
install -m 0644 "$artifacts/dpu.bfb" /var/lib/dpf/firmware/dpu.bfb
install -m 0644 "$artifacts/dpu-installer-template.img" /usr/share/nico-local/boot-artifacts/dpu-installer-template.img
install -d -m 0700 /var/lib/dpf/tls
if [[ ! -s /var/lib/dpf/tls/redfish.key ]]; then
  (umask 077; openssl req -x509 -newkey rsa:3072 -nodes -days 365 \
    -subj /CN=dpf-infrastructure -addext subjectAltName=IP:192.168.50.250 \
    -keyout /var/lib/dpf/tls/redfish.key -out /var/lib/dpf/tls/redfish.crt)
fi
cat >/etc/systemd/system/dpf-registry.service <<'UNIT'
[Unit]
Description=DPF lab container registry
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/bin/podman run --rm --replace --name dpf-registry --network host -e REGISTRY_HTTP_ADDR=192.168.50.250:32000 -v /var/lib/dpf/registry:/var/lib/registry docker.io/library/registry:2.8.3
Restart=on-failure
RestartSec=5
[Install]
WantedBy=multi-user.target
UNIT
cat >/etc/systemd/system/dpf-firmware.service <<'UNIT'
[Unit]
Description=DPF repository OS download endpoint
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/bin/python3 -m http.server 8080 --bind 192.168.50.250 --directory /var/lib/dpf/firmware
User=nobody
Group=nogroup
Restart=on-failure
[Install]
WantedBy=multi-user.target
UNIT
cat >/etc/systemd/system/dpf-bfb-endpoint.service <<'UNIT'
[Unit]
Description=DPF provisioning registry endpoint on the admin subnet
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/bin/socat TCP-LISTEN:30085,bind=192.168.50.250,reuseaddr,fork TCP:192.168.50.10:30085
Restart=on-failure
[Install]
WantedBy=multi-user.target
UNIT
cat >/etc/systemd/system/dpf-bmc-proxy@.service <<'UNIT'
[Unit]
Description=DPF Redfish provisioning proxy %i
After=network-online.target
Wants=network-online.target
[Service]
ExecStart=/usr/local/libexec/dpf-bmc-proxy %i /var/lib/dpf/tls/redfish.crt /var/lib/dpf/tls/redfish.key
Restart=on-failure
RestartSec=5
[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now dpf-registry dpf-firmware dpf-bfb-endpoint dpf-bmc-proxy@1 dpf-bmc-proxy@2
for attempt in {1..120}; do
  if curl -fsS http://192.168.50.250:32000/v2/ >/dev/null; then break; fi
  if [[ $attempt == 120 ]]; then echo 'DPF container registry did not become ready.' >&2; exit 1; fi
  sleep 1
done
# Optional OCI/container archives are deployment inputs, never captured VM disks.
for archive in "$artifacts"/*.tar; do
  [[ -f $archive ]] || continue
  podman load -i "$archive"
done
if [[ -f $artifacts/image-references ]]; then
  while IFS= read -r image; do
    [[ -n $image ]] || continue
    target="192.168.50.250:32000/${image#*/}"
    if [[ $image != "$target" ]]; then podman tag "$image" "$target"; fi
    podman push --tls-verify=false "$target"
  done <"$artifacts/image-references"
fi
