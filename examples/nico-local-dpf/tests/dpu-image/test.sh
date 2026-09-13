#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
image=$example_dir/dpu/Image.pkr.hcl

# BlueField ships a loopback-only bootstrap config; DPF installs Multus's
# primary config later. Preserve the upstream payload, including the absent
# network name: this must not become a usable standalone pod network.
jq -e '. == {cniVersion:"0.3.1",type:"loopback"}' \
  "$example_dir/dpu/99-loopback.conf" >/dev/null
grep -Fq 'source      = "99-loopback.conf"' "$image"
grep -Fq 'destination = "/tmp/99-loopback.conf"' "$image"
grep -Fq 'sudo install -m 0644 /tmp/99-loopback.conf /etc/cni/net.d/99-loopback.conf' "$image"
grep -Fq 'sudo test -x /opt/cni/bin/loopback' "$image"
if rg -n '10-flannel\.conflist' "$image"; then
  echo 'DPU image must not bootstrap a standalone Flannel pod network' >&2
  exit 1
fi

# Check the shell payload without invoking an image builder or booting a VM.
awk '/content     = <<-SCRIPT/ {inside=1; next}
  inside && /^    SCRIPT$/ {exit}
  inside {sub(/^      /, ""); gsub(/\$\$\{/, "${"); print}' "$image" | sh -n

# Model systemd's unit cache: cloud-init has written a new hardware drop-in,
# but restart cannot pick up its Wants until daemon-reload. Execute the actual
# boot snippet with a process stub, without touching the development host.
hardware_restart=$(awk '
  /append_environment DPU_SERIAL "\$DPU_SERIAL"/ {inside=1; next}
  inside {sub(/^      /, ""); print}
  inside && /systemctl restart nico-local-hardware-init.service/ {exit}
' "$image")
(
  reloaded=false
  systemctl() {
    case "$*" in
      daemon-reload) reloaded=true ;;
      'restart nico-local-hardware-init.service')
        [[ $reloaded == true ]] || { echo 'Hardware restart missed cloud-init unit dependencies' >&2; return 1; } ;;
      *) echo "Unexpected bootstrap command: $*" >&2; return 1 ;;
    esac
  }
  eval "$hardware_restart"
)

if rg -n 'standalone\)|nico-dpu-agent\)|nico_local_nvue_binary|NVUE_USERNAME|NVUE_PASSWORD|prepare-nico-dpu-containers|configure-nico-dpu-container-pull-policy|vm-nico-dpu-scout.service|vm-nico-dpu-agent-scout.conf' "$image" ||
  rg -n 'nvue_binary|src/nico-hardware-shim' "$example_dir/prepare.sh"; then
  echo 'DPF image must not package the legacy NVUE/Podman control path' >&2
  exit 1
fi
for retired in \
  src/nico-hardware-shim/main.go src/nico-hardware-shim/main_test.go \
  dpu/prepare-containers.sh dpu/configure-container-pull-policy.sh \
  dpu/vm-nico-dpu-scout.service dpu/vm-nico-dpu-agent-scout.conf; do
  test ! -e "$example_dir/$retired"
done

grep -Fq 'DPU_CONTROL_MODE=$${DPU_CONTROL_MODE:-dpf}' "$image"
grep -Fq '[ "$DPU_CONTROL_MODE" = dpf ]' "$image"
grep -Fq 'systemctl restart nico-local-hardware-init.service' "$image"
grep -Fq 'systemctl enable --now nico-local-host-link.service' "$image"
grep -Fq 'systemctl disable --now nico-hardware-shim.service' "$image"
grep -Fq '/usr/local/libexec/run-nico-dpu-scout' "$image"
for adapter in hbn_ip platform_detect firmware_media ovsdb_proxy; do
  grep -Fq "source      = var.nico_local_${adapter}_binary" "$image"
done
grep -Fq 'systemctl enable nico-local-ovsdb-proxy.service' "$image"
grep -Fq 'build_binary arm64 ovsdb-proxy -buildvcs=false' "$example_dir/prepare.sh"
proxy_unit=$example_dir/dpu/nico-local-ovsdb-proxy.service
grep -Fxq 'RuntimeDirectoryPreserve=yes' "$proxy_unit"
grep -Fxq 'BindReadOnlyPaths=/var/run/openvswitch:/run/nico-native-ovs' "$proxy_unit"
grep -Fxq 'ExecStart=/usr/local/libexec/nico-local-ovsdb-proxy /run/nico-local-ovs /run/nico-native-ovs' "$proxy_unit"
echo 'DPU image has one native DPF path; hardware adapters and Scout are retained'
