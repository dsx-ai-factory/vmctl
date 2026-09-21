# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

packer {
  required_version = ">= 1.14.0"
}

variable "nico_host_arch" {
  type    = string
  default = "x86_64"

  validation {
    condition     = contains(["x86_64", "aarch64"], var.nico_host_arch)
    error_message = "NICo host architecture must be x86_64 or aarch64."
  }
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

source "file" "host" {
  content = "vm NICo local DPF PXE host disk seed\n"
  target  = "output/host/seed"
}

build {
  sources = ["source.file.host"]

  post-processors {
    post-processor "shell-local" {
      inline = [
        "mkdir -p output/host",
        "rm -f output/host/host.qcow2",
        "qemu-img create -f qcow2 output/host/host.qcow2 20G"
      ]
    }
    post-processor "artifice" {
      files = ["output/host/host.qcow2"]
    }
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = var.nico_host_arch
  vm_cpus       = "1"
  vm_memory_mib = "16384"
  vm_boot_once  = "network"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm" } })
}
