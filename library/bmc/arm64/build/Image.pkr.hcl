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
  vm_name = "library/bmc-arm64"
  vm_from = "library/ubuntu-26.04-arm64:latest"
  vm_input_paths = [
    "bmc/provision.sh",
    "bmc/build-inputs.sh",
    "bmc/bmc-mock",
    "bmc/defaults.env",
    "bmc/first-boot.sh",
    "bmc/run-bmc-mock.sh",
    "bmc/shims",
    "bmc/vm-bmc-mock.service",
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

variable "vm_accelerator" {
  type    = string
  default = "tcg"
  validation {
    condition     = contains(["kvm", "tcg"], var.vm_accelerator)
    error_message = "VM accelerator must be kvm or tcg."
  }
}

variable "vm_cpu_model" {
  type    = string
  default = "cortex-a72"
}

# Public build arguments: vm_* names are reserved by the vm CLI.
variable "bmc_accelerator" {
  type = string
  default = ""
  validation {
    condition = contains(["", "kvm", "tcg"], var.bmc_accelerator)
    error_message = "BMC accelerator must be empty, kvm, or tcg."
  }
}
variable "bmc_cpu_model" {
  type = string
  default = ""
}

source "qemu" "bmc" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = "qemu-system-aarch64"
  accelerator          = var.bmc_accelerator != "" ? var.bmc_accelerator : var.vm_accelerator
  machine_type         = "virt"
  cpu_model            = var.bmc_cpu_model != "" ? var.bmc_cpu_model : var.vm_cpu_model
  efi_boot             = true
  efi_firmware_code    = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars    = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars     = true
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "8G"
  output_directory     = "output/bmc"
  vm_name              = "bmc.qcow2"
  memory               = 1024
  cpus                 = 1
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "30m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-bmc-arm64\nlocal-hostname: bmc\n"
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
  sources = ["source.qemu.bmc"]

  provisioner "file" {
    source      = "../../output/shims/vm-bmc-virsh"
    destination = "/tmp/vm-bmc-virsh"
    generated   = true
  }

  provisioner "file" {
    source      = "../../run-bmc-mock.sh"
    destination = "/tmp/vm-run-bmc-mock"
  }

  provisioner "file" {
    source      = "../../vm-bmc-mock.service"
    destination = "/tmp/vm-bmc-mock.service"
  }

  provisioner "file" {
    source = "../../output/container/arm64/bmc-mock.tar"
    destination = "/tmp/bmc-mock.tar"
    generated = true
  }

  provisioner "file" {
    source = "../../output/container/arm64/bmc-mock.tar.sha256"
    destination = "/tmp/bmc-mock.tar.sha256"
    generated = true
  }

  provisioner "file" {
    source = "../../output/container/arm64/image.env"
    destination = "/tmp/bmc-image.env"
    generated = true
  }

  provisioner "file" {
    source = "../../defaults.env"
    destination = "/tmp/bmc-defaults"
  }

  provisioner "file" {
    source = "../../first-boot.sh"
    destination = "/tmp/bmc-first-boot"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "../../provision.sh"
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = "aarch64"
  vm_cpus       = "1"
  vm_memory_mib = "1024"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", attempts = 60, interval = "2s", timeout = "30s", user = "vm", command = ["sh", "-ceu", "systemctl is-active --quiet vm-bmc-mock.service; curl --fail --silent --show-error --insecure https://127.0.0.1/redfish/v1/"] } })
}
