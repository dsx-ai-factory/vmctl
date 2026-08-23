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

source "file" "node" {
  content = "vm BMC target disk seed\n"
  target  = "output/node/seed"
}

build {
  sources = ["source.file.node"]

  post-processors {
    post-processor "shell-local" {
      inline = [
        "mkdir -p output/node",
        "rm -f output/node/node.qcow2",
        "qemu-img create -f qcow2 output/node/node.qcow2 20G"
      ]
    }
    post-processor "artifice" {
      files = ["output/node/node.qcow2"]
    }
    post-processor "manifest" {
      output = "packer-manifest.json"
      custom_data = {
        "vm.disk_path"  = "output/node/node.qcow2"
        "vm.format"     = "qcow2"
        "vm.arch"       = "x86_64"
        "vm.cpus"       = "2"
        "vm.memory_mib" = "12288"
        "vm.boot_once"  = "network"
        "vm.ssh_user"   = "vm"
        "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm" } })
      }
    }
  }
}
