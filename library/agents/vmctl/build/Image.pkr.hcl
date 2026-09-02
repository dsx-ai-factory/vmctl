# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

packer {
  required_version = ">= 1.14.0"
  required_plugins {
    qemu = {
      version = "= 1.1.5"
      source  = "github.com/hashicorp/qemu"
    }
  }
}

locals {
  vm_name = "library/vmctl-dev"
  vm_from = "library/ubuntu-26.04-amd64:latest"
  vm_repository_input_paths = [
    "cmd/vm",
    "go.mod",
    "go.sum",
    "internal",
  ]
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "vm_parent_url" { type = string }
variable "vm_parent_checksum" { type = string }
variable "vm_parent_virtual_size_bytes" { type = string }

source "qemu" "vmctl_dev" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  accelerator          = "kvm"
  cpu_model            = "host"
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_discard         = "unmap"
  disk_detect_zeroes   = "unmap"
  disk_size            = "220G"
  output_directory     = "output/vmctl-dev"
  vm_name              = "vmctl-dev.qcow2"
  memory               = 8192
  cpus                 = 4
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "20m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-vmctl-dev\nlocal-hostname: vmctl-dev\n"
    "user-data" = <<-CLOUD
      #cloud-config
      users:
        - name: vm
          groups: [adm, sudo]
          shell: /bin/bash
          sudo: ALL=(ALL) NOPASSWD:ALL
          ssh_authorized_keys:
            - ${var.vm_ssh_authorized_key}
      disable_root: true
      ssh_pwauth: false
    CLOUD
  }
}

build {
  sources = ["source.qemu.vmctl_dev"]

  provisioner "file" {
    source      = "../output/vm"
    destination = "/tmp/vm-current"
    generated   = true
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "../provision.sh"
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/vmctl-dev/vmctl-dev.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "8"
      "vm.memory_mib" = "16384"
      "vm.cpu_model"  = "host"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "test -f /var/lib/vmctl-dev/doctor-passed; systemctl is-active --quiet sshd-vsock.socket"] } })
    }
  }
}
