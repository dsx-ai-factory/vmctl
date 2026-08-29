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
	vm_name = "library/nico"
  vm_from = "library/ubuntu-26.04-amd64"
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "microk8s_channel" {
  type    = string
  default = "1.32/stable"
}

variable "vm_parent_url" { type = string }
variable "vm_parent_checksum" { type = string }
variable "vm_parent_virtual_size_bytes" { type = string }

source "qemu" "nico" {
  iso_url      = var.vm_parent_url
  iso_checksum = var.vm_parent_checksum
  disk_image   = true
  headless     = true
  format       = "qcow2"
  use_backing_file = true
  skip_compaction  = true
  disk_size        = "150G"
  output_directory = "output/nico"
  vm_name           = "nico.qcow2"
  memory            = 4096
  cpus              = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "20m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-nico\nlocal-hostname: nico\n"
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
  sources = ["source.qemu.nico"]

  provisioner "file" {
    destination = "/tmp/nico-microk8s-defaults"
    content     = <<-ENVIRONMENT
      NICO_MICROK8S_CHANNEL='${var.microk8s_channel}'
    ENVIRONMENT
  }

  provisioner "file" {
    source      = "../first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }

  provisioner "file" {
    source      = "../kubectl.sh"
    destination = "/tmp/kubectl"
  }

  provisioner "file" {
    source      = "../helm.sh"
    destination = "/tmp/helm"
  }

  provisioner "file" {
    source      = "prepare-certificate-refresh.sh"
    destination = "/tmp/vm-nico-prepare-certificate-refresh"
  }

  provisioner "file" {
    source      = "refresh-certificates.sh"
    destination = "/tmp/vm-nico-refresh-certificates"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "../provision.sh"
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/nico/nico.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "8"
      "vm.memory_mib" = "16384"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "test -f /run/vm-nico-microk8s-ready; /snap/bin/microk8s status --wait-ready >/dev/null"], attempts = 100, interval = "20s" } })
    }
  }
}
