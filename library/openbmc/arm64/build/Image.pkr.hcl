# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
packer {
  required_version = ">= 1.14.0"
}

locals {
  vm_arch       = "aarch64"
  vm_format     = "qcow2"
  vm_cpus       = "1"
  vm_memory_mib = "1024"
  vm_ssh_user   = "root"
  vm_probes = jsonencode({ version = 1, readiness = {
    provider = "ssh", user = "root", attempts = 60, interval = "2s", timeout = "5s",
    command = ["sh", "-ec", "systemctl is-active --quiet vmctl-power && curl -kfsS https://127.0.0.1/redfish/v1/"]
  } })
}

source "file" "openbmc" {
  source = "inputs/openbmc.qcow2"
  target = "output/openbmc.qcow2"
}

build {
  sources = ["source.file.openbmc"]
}
