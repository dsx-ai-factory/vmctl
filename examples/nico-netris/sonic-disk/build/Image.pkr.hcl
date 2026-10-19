# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Package an existing standalone vendor qcow2 without modifying its contents.
# Use a distinct tag for upstream SONiC versus Dell SONiC qualification.
packer {
  required_version = ">= 1.14.0"
}
variable "source_disk_sha256" {
  type = string
  validation {
    condition = can(regex("^[0-9a-f]{64}$", var.source_disk_sha256))
    error_message = "Source disk checksum must be a lowercase SHA256 digest."
  }
}
variable "vm_ssh_authorized_key" {
  type = string
  sensitive = true
}
variable "vm_ssh_private_key_file" {
  type = string
  sensitive = true
}
source "file" "sonic" {
  content = "Verified SONiC virtual disk packaging\n"
  target = "output/sonic/seed"
}
build {
  sources = ["source.file.sonic"]
  post-processors {
    post-processor "shell-local" {
      environment_vars = [
        "SONIC_SOURCE_DISK=inputs/source_disk",
        "SONIC_SOURCE_SHA256=${var.source_disk_sha256}",
      ]
      inline = ["python3 package.py"]
    }
    post-processor "artifice" {
      files = ["output/sonic/sonic.qcow2"]
    }
  }
}
locals {
  vm_format = "qcow2"
  vm_arch = "x86_64"
  vm_cpus = "2"
  vm_memory_mib = "4096"
  vm_ssh_user = "admin"
}
