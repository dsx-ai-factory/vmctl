# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

packer {
  required_version = ">= 1.14.0"
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

source "file" "dpu_target" {
  content = "vm NICo local PXE DPU disk seed\n"
  target  = "output/dpu-target/seed"
}

build {
  sources = ["source.file.dpu_target"]

  post-processors {
    post-processor "shell-local" {
      inline = [
        "mkdir -p output/dpu-target",
        "rm -f output/dpu-target/dpu-target.qcow2",
        "qemu-img create -f qcow2 output/dpu-target/dpu-target.qcow2 12G"
      ]
    }
    post-processor "artifice" {
      files = ["output/dpu-target/dpu-target.qcow2"]
    }
    post-processor "manifest" {
      output = "packer-manifest.json"
      custom_data = {
        "vm.disk_path"  = "output/dpu-target/dpu-target.qcow2"
        "vm.format"     = "qcow2"
        "vm.arch"       = "aarch64"
        "vm.cpus"       = "4"
        "vm.memory_mib" = "4096"
        "vm.boot_once"  = "network"
        "vm.ssh_user"   = "vm"
        "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["test", "-f", "/run/vm-behavioral-dpu-ready"], attempts = 100, interval = "3s", timeout = "3s" } })
      }
    }
  }
}
