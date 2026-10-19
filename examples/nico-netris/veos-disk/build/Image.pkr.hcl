# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
packer {
  required_version = ">= 1.14.0"
}
variable "source_disk_sha256" {
  type    = string
  default = ""
  validation {
    condition     = var.source_disk_sha256 == "" || can(regex("^[0-9a-f]{64}$", var.source_disk_sha256))
    error_message = "Source disk checksum must be empty or a lowercase SHA256 digest."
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
# No vendor download or VM boot: the post-processor validates and packages
# the user-provided disk, failing the build if it is unavailable or invalid.
source "file" "veos" {
  content = "User-supplied vEOS disk packaging\n"
  target  = "output/veos/seed"
}
build {
  sources = ["source.file.veos"]
  post-processors {
    post-processor "shell-local" {
      environment_vars = [
        "VEOS_SOURCE_DISK=inputs/source_disk",
        "VEOS_SOURCE_SHA256=${var.source_disk_sha256}",
      ]
      inline = ["python3 package.py"]
    }
    post-processor "artifice" {
      files = ["output/veos/veos.qcow2"]
    }
  }
}
locals {
  vm_format     = "qcow2"
  vm_arch       = "x86_64"
  vm_cpus       = "2"
  vm_memory_mib = "4096"
  vm_ssh_user   = "admin"
}
