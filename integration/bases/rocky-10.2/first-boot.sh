#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

. /etc/vm/environment
: "${VM_INTEGRATION_SSH_AUTHORIZED_KEY:?VM_INTEGRATION_SSH_AUTHORIZED_KEY is required}"

modprobe kvm
if grep -q svm /proc/cpuinfo; then
  modprobe kvm_amd
else
  modprobe kvm_intel
fi
modprobe vhost_vsock

case "$VM_INTEGRATION_SSH_AUTHORIZED_KEY" in
  ssh-ed25519\ *) ;;
  *)
    echo "VM_INTEGRATION_SSH_AUTHORIZED_KEY must be an Ed25519 SSH public key" >&2
    exit 1
    ;;
esac

install -d -o vm -g vm -m 0700 /home/vm/.ssh
temporary_key=$(mktemp /home/vm/.ssh/.authorized_keys.XXXXXX)
trap 'rm -f "$temporary_key"' EXIT
printf '%s\n' "$VM_INTEGRATION_SSH_AUTHORIZED_KEY" >"$temporary_key"
chown vm:vm "$temporary_key"
chmod 0600 "$temporary_key"
mv "$temporary_key" /home/vm/.ssh/authorized_keys
trap - EXIT
restorecon -RF /home/vm/.ssh
install -m 0644 /dev/null /run/vm-integration-ready
