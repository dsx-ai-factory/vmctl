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

variable "registry_layer_size_bytes" {
  type    = number
  default = 4294967297
}

source "file" "large" {
  content = "vm registry-transfer large-layer seed\n"
  target  = "output/large/seed"
}

build {
  sources = ["source.file.large"]

  post-processors {
    post-processor "shell-local" {
      inline = [
        "mkdir -p output/large",
        "rm -f output/large/large.raw",
        "head -c ${var.registry_layer_size_bytes} /dev/urandom >output/large/large.raw",
        "test \"$(stat -c %s output/large/large.raw)\" = ${var.registry_layer_size_bytes}"
      ]
    }
    post-processor "artifice" {
      files = ["output/large/large.raw"]
    }
    post-processor "manifest" {
      output = "packer-manifest.json"
      custom_data = {
        "vm.disk_path"  = "output/large/large.raw"
        "vm.format"     = "raw"
        "vm.arch"       = "x86_64"
        "vm.cpus"       = "1"
        "vm.memory_mib" = "1024"
      }
    }
  }
}
