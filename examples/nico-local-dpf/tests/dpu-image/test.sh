#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)
image=$example_dir/dpu/Image.pkr.hcl

# HBN's native initializer chroots into the DPU and uses its nsenter. Keep
# the DPU on the BlueField Ubuntu release, with packages built for that ABI.
repo_root=$(cd -- "$example_dir/../.." && pwd)
grep -Fq 'vm_from = "library/ubuntu-24.04-arm64:latest"' \
  "$repo_root/library/dpu/build/Image.pkr.hcl"
python3 - "$repo_root/library" <<'PY'
from pathlib import Path
import sys
import yaml

library = Path(sys.argv[1])
catalog = yaml.safe_load((library / "catalog.yaml").read_text())
assert catalog["images"]["dpu"]["parent"] == "ubuntu-24.04-arm64"
root = catalog["images"]["ubuntu-24.04-arm64"]
assert (library / root["source"] / "Image.pkr.hcl").is_file()
acceptance = catalog["tests"][root["test"]]
assert acceptance["images"] == ["ubuntu-24.04-arm64"]
assert (library / acceptance["source"] / "test.sh").is_file()
PY
grep -Fxq 'repository=https://linux.mellanox.com/public/repo/doca/3.4.0/ubuntu24.04/arm64-sbsa' \
  "$example_dir/dpu/install-doca-openvswitch.sh"

# Noble's cloud kernel lacks fwctl and omits software RDMA. The HWE image
# includes both; the library's boot test verifies the actual kernel interfaces.
dependency_install=$(awk '
  /^apt-get .* install / {inside=1}
  inside {print}
  inside && !/\\$/ {exit}
' "$repo_root/library/dpu/provision.sh")
(
  apt-get() {
    local package
    for package in "$@"; do
      [[ $package != linux-image-generic-hwe-24.04 ]] || return 0
    done
    echo 'DPU image is missing the HWE kernel required by native services' >&2
    return 1
  }
  eval "$dependency_install"
)
grep -Fxq 'modprobe rdma_rxe' "$example_dir/dpu/install-kubernetes.sh"
grep -Fxq 'modprobe fwctl' "$example_dir/dpu/install-kubernetes.sh"
grep -Fxq 'test -d /sys/class/fwctl' "$example_dir/dpu/install-kubernetes.sh"

# Avoid the slow kernel-image scan under ARM emulation, not needrestart's
# service/library checks. Evaluate the actual configuration as Perl.
restart_config=90-nico-local-needrestart.conf
perl -e '
  our %nrconf = (kernelhints => 1, restart => "a", interpscan => 1);
  my $loaded = do $ARGV[0];
  die "cannot load needrestart configuration: $@ $!" unless defined $loaded;
  die "unexpected needrestart configuration" unless
    $nrconf{kernelhints} == 0 && $nrconf{restart} eq "a" &&
    $nrconf{interpscan} == 1 && keys(%nrconf) == 3;
' "$example_dir/dpu/$restart_config"
grep -Fq "source      = \"$restart_config\"" "$image"
grep -Fq "destination = \"/tmp/$restart_config\"" "$image"
grep -Fq 'sudo install -d -m 0755 /etc/needrestart/conf.d' "$image"
grep -Fq "sudo install -m 0644 /tmp/$restart_config /etc/needrestart/conf.d/$restart_config" "$image"

# Netplan's generated cleanup unit has a 10-second start timeout, which is
# too short on an emulated ARM DPU. Ship only a bounded timeout override;
# retain upstream's cleanup command and failure handling.
cleanup_override=10-nico-local-netplan-timeout.conf
test -f "$example_dir/dpu/$cleanup_override"
test "$(sed '/^[[:space:]]*#/d; /^[[:space:]]*$/d' "$example_dir/dpu/$cleanup_override")" = "$(printf '[Service]\nTimeoutStartSec=120s')"
grep -Fq "source      = \"$cleanup_override\"" "$image"
grep -Fq "destination = \"/tmp/$cleanup_override\"" "$image"
grep -Fq 'sudo install -d -m 0755 /etc/systemd/system/netplan-ovs-cleanup.service.d' "$image"
grep -Fq "sudo install -m 0644 /tmp/$cleanup_override /etc/systemd/system/netplan-ovs-cleanup.service.d/$cleanup_override" "$image"

# Execute build cloud-init's early commands against a systemd model. The mask
# must be runtime-only so unattended updates return on the deployed DPU's boot.
build_bootcmd=$(awk '
  /^      bootcmd:/ {inside=1; next}
  inside && /^      [[:alnum:]_]+:/ {exit}
  inside && /^          / {sub(/^          /, ""); print}
' "$image")
(
  upgrades_masked=false
  systemctl() {
    case "$*" in
      'mask --runtime apt-daily.service apt-daily-upgrade.service') upgrades_masked=true ;;
      *) echo "Unexpected image-build command: $*" >&2; return 1 ;;
    esac
  }
  eval "$build_bootcmd"
  [[ $upgrades_masked == true ]] || {
    echo 'Automatic upgrades can race image-build package installation' >&2
    exit 1
  }
)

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

# DPF owns kubelet startup after creating SFs, including on later boots.
kubelet_setup=$(sed -n '/^systemctl .*kubelet\.service$/p' "$example_dir/dpu/install-kubernetes.sh")
(
  kubelet_enabled=true
  kubelet_running=true
  systemctl() {
    case "$*" in
      'stop kubelet.service') kubelet_running=false ;;
      'enable kubelet.service') kubelet_enabled=true ;;
      'disable --now kubelet.service') kubelet_enabled=false; kubelet_running=false ;;
      'start kubelet.service') kubelet_running=true ;;
      *) echo "Unexpected kubelet setup command: $*" >&2; return 1 ;;
    esac
  }
  eval "$kubelet_setup"
  [[ $kubelet_running == false ]] || {
    echo 'Image build must leave kubelet stopped until enrollment' >&2
    exit 1
  }
  [[ $kubelet_enabled == false ]] || {
    echo 'Image must leave kubelet startup ordering to the native DPU agent' >&2
    exit 1
  }
)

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
