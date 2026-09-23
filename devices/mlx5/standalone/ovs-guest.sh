#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Install the software forwarding backend before the device service starts.
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
if [[ $# == 1 ]]; then
    packages=("$1"/*.deb)
    [[ -f ${packages[0]} ]]
    # --no-download also disables acquisition from explicit local .deb paths.
    # Put the packages where APT verifies cached archives against its indexes.
    install -m 0644 "${packages[@]}" /var/cache/apt/archives/
    apt-get -o DPkg::Lock::Timeout=120 --no-download install -y openvswitch-switch
else
    apt-get -o DPkg::Lock::Timeout=120 update
    apt-get -o DPkg::Lock::Timeout=120 install -y openvswitch-switch
fi
systemctl enable --now openvswitch-switch
ovs-vsctl --timeout=5 set Open_vSwitch . other_config:hw-offload=false
