#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

device=''
for path in /sys/bus/pci/devices/*; do
  if [[ $(cat "$path/vendor") == 0x1234 && $(cat "$path/device") == 0x11f0 ]]; then
    [[ -z $device ]] || { echo 'More than one simple PCI device found.' >&2; exit 1; }
    device=$path
  fi
done
[[ -n $device ]] || { echo 'Simple PCI device not found.' >&2; exit 1; }

if [[ $1 == prepare ]]; then
  # UIO is only an interrupt observer for this test, not a device runtime.
  if ! modinfo uio_pci_generic >/dev/null 2>&1; then
    apt-get update
    DEBIAN_FRONTEND=noninteractive apt-get install -y "linux-modules-extra-$(uname -r)"
  fi
  modprobe uio_pci_generic
  if [[ ! -L $device/driver ]]; then
    printf '%s\n' uio_pci_generic >"$device/driver_override"
    printf '%s\n' "${device##*/}" >/sys/bus/pci/drivers_probe
  fi
  [[ $(basename "$(readlink "$device/driver")") == uio_pci_generic ]]
  echo "Simple PCI endpoint: $device"
  exit 0
fi

shopt -s nullglob
uio=("$device"/uio/uio*)
[[ ${#uio[@]} == 1 ]] || { echo 'Expected one UIO interrupt observer.' >&2; exit 1; }
exec /tmp/doorbell-check "$device" "/dev/${uio[0]##*/}" "$1"
