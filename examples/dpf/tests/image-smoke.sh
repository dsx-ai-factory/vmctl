#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example=$(cd -- "$(dirname -- "$0")/.." && pwd)
"$example/scripts/check-host.sh"
role=${1:?Usage: image-smoke.sh probe|management|control-plane|host|infrastructure}
case "$role" in probe|management|control-plane|host|infrastructure) ;; *) echo 'Unsupported role' >&2; exit 2 ;; esac
work=$(mktemp -d)
cleanup() {
  result=$?
  if ! vm stack -f "$work/vm.yaml" down --force; then
    printf 'Smoke cleanup failed; retained stack file: %s\n' "$work/vm.yaml" >&2
    exit 1
  fi
  rm -rf -- "$work"
  exit "$result"
}
python3 - "$role" "$work/vm.yaml" <<'PY'
import sys,yaml
role,path=sys.argv[1:]
name='dpf-smoke-'+role
check='test "$(cat /usr/share/dpf/role)" = '+role+'; command -v iperf3; command -v tcpdump'
if role in ('management','control-plane','host'):
    check+='; kubeadm version -o short; kubectl version --client; systemctl is-active --quiet containerd'
if role=='management':check+='; helm version --short'
if role=='infrastructure':check+='; command -v dnsmasq; command -v podman'
config={'version':'0.6','name':name,'vms':{name:{'image':'dpf/'+role+':latest','arch':'aarch64','accelerator':'kvm','cpu_model':'host','firmware':'/usr/share/AAVMF/AAVMF_CODE.fd','cpus':1,'memory_mib':2048,'allow_egress':True,'wait_ready':True,'ready_timeout':'5m','probes':{'readiness':{'provider':'ssh','user':'vm','command':['bash','-ceu',check],'attempts':30,'interval':'2s','timeout':'10s'}}}}}
with open(path,'w') as f:yaml.safe_dump(config,f)
PY
trap cleanup EXIT
vm stack -f "$work/vm.yaml" up
vm shell "dpf-smoke-$role" -- uname -m
