#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
example_dir=$(cd -- "$test_dir/../.." && pwd)
consumer=$example_dir/dpu/dpf-media-seed.sh
service=$example_dir/dpu/nico-local-dpf-media-seed.service
case_dir=$(mktemp -d)
cleanup() {
  rm -rf -- "$case_dir"
}
trap cleanup EXIT

media_root=$case_dir/media
target_root=$case_dir/target
cloud_init_calls=$case_dir/cloud-init-calls
cloud_init=$case_dir/cloud-init
mkdir -p -- "$media_root" "$target_root"
cat >"$cloud_init" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ $* == 'clean --logs' ]]
printf 'clean\n' >>"$NICO_DPF_CLOUD_INIT_CALLS"
EOF
chmod 0755 "$cloud_init"

write_media() {
  local user_data=$1
  printf 'network:\n  config: disabled\n' >"$media_root/dpf.cfg"
  printf 'instance-id: nico-local-dpf-%064d\n' 0 >"$media_root/meta-data"
  printf '%s' "$user_data" >"$media_root/user-data"
  (
    cd -- "$media_root"
    sha256sum dpf.cfg meta-data user-data >SHA256SUMS
  )
}

run_consumer() {
  NICO_DPF_MEDIA_ROOT=$media_root \
  NICO_DPF_TARGET_ROOT=$target_root \
  NICO_DPF_CLOUD_INIT_BIN=$cloud_init \
  NICO_DPF_CLOUD_INIT_CALLS=$cloud_init_calls \
    bash "$consumer"
}

write_media $'#cloud-config\nwrite_files: []\n'
run_consumer
cmp -s "$media_root/dpf.cfg" \
  "$target_root/etc/cloud/cloud.cfg.d/dpf.cfg"
cmp -s "$media_root/user-data" \
  "$target_root/var/lib/cloud/seed/nocloud-net/user-data"
cmp -s "$media_root/meta-data" \
  "$target_root/var/lib/cloud/seed/nocloud-net/meta-data"
[[ $(<"$target_root/etc/cloud/cloud.cfg.d/nico-local-dpf-seed.cfg") == \
  $'datasource:\n  NoCloud:\n    fs_label: null' ]]
[[ $(stat -c %a "$target_root/etc/cloud/cloud.cfg.d/dpf.cfg") == 644 ]]
[[ $(stat -c %a "$target_root/etc/cloud/cloud.cfg.d/nico-local-dpf-seed.cfg") == 644 ]]
[[ $(stat -c %a "$target_root/var/lib/cloud/seed/nocloud-net/user-data") == 600 ]]
[[ $(stat -c %a "$target_root/var/lib/cloud/seed/nocloud-net/meta-data") == 600 ]]
[[ $(stat -c %a "$target_root/var/lib/nico-local/dpf-firmware-media.sha256") == 600 ]]
[[ $(wc -l <"$cloud_init_calls") -eq 1 ]]

# A restart with the same inserted media is idempotent.
run_consumer
[[ $(wc -l <"$cloud_init_calls") -eq 1 ]]

# Lost seed state is repaired even when the media digest is unchanged.
rm -- "$target_root/etc/cloud/cloud.cfg.d/nico-local-dpf-seed.cfg"
run_consumer
[[ $(wc -l <"$cloud_init_calls") -eq 2 ]]

# New firmware media replaces the seed and resets cloud-init exactly once.
write_media $'#cloud-config\nruncmd: []\n'
run_consumer
grep -Fqx 'runcmd: []' \
  "$target_root/var/lib/cloud/seed/nocloud-net/user-data"
[[ $(wc -l <"$cloud_init_calls") -eq 3 ]]

# Corrupt or unexpected media must fail closed without touching cloud-init.
printf 'tampered\n' >>"$media_root/user-data"
if run_consumer 2>/dev/null; then
  echo 'DPU media consumer accepted a checksum mismatch' >&2
  exit 1
fi
[[ $(wc -l <"$cloud_init_calls") -eq 3 ]]
write_media $'not-cloud-config\n'
if run_consumer 2>/dev/null; then
  echo 'DPU media consumer accepted invalid cloud-init data' >&2
  exit 1
fi
[[ $(wc -l <"$cloud_init_calls") -eq 3 ]]

grep -Fq 'Before=cloud-init-local.service' "$service"
grep -Fq 'RequiredBy=cloud-init-local.service' "$service"
grep -Fq 'RestrictAddressFamilies=AF_UNIX' "$service"
if rg -n 'AF_INET|LISTEN_PORT|CONTROL_PLANE_LINK_LOCAL|do_POST' \
    "$consumer" "$service"; then
  echo 'DPU firmware media consumer must not expose a network receiver' >&2
  exit 1
fi

if rg -n \
    'skip-dpu-provisioning|host_kube patch dpu[[:space:]]|join-dpf-cluster|create-dpf-join-data|kubeadm join|vm shell.*dpu' \
    "$example_dir/provision-dpf.sh"; then
  echo "DPF watcher must not provision or enter a DPU guest" >&2
  exit 1
fi
grep -Fq 'wait_for_dpu_node "$dpu"' "$example_dir/provision-dpf.sh"
grep -Fq 'dpu_kube get "node/$dpu" -o name' "$example_dir/provision-dpf.sh"
grep -Fq "'.status.phase // empty'" "$example_dir/provision-dpf.sh"

echo "NICo-local DPF lifecycle tests passed"
