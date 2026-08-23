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

source "file" "workload" {
  content = "vm integration workload disk seed\n"
  target  = "output/workload/seed"
}

build {
  sources = ["source.file.workload"]

  post-processors {
    post-processor "shell-local" {
      inline = [
        "mkdir -p output/workload",
        "rm -f output/workload/workload.qcow2",
        "qemu-img create -f qcow2 output/workload/workload.qcow2 20G"
      ]
    }
    post-processor "artifice" {
      files = ["output/workload/workload.qcow2"]
    }
    post-processor "manifest" {
      output = "packer-manifest.json"
      custom_data = {
        "vm.disk_path"  = "output/workload/workload.qcow2"
        "vm.format"     = "qcow2"
        "vm.arch"       = "x86_64"
        "vm.cpus"       = "2"
        "vm.memory_mib" = "12288"
        "vm.boot_once"  = "network"
        "vm.ssh_user"   = "vm"
        "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", attempts = 100, interval = "15s", timeout = "3s", command = ["sh", "-ceu", ". /etc/os-release; test \"$VERSION_ID\" = 26.04"] } })
      }
    }
  }
}
