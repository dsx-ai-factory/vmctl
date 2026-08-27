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
  vm_from = "library/bmc"
}

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "nico_bmc_image" {
  type    = string
  default = "10.0.2.2:5000/nico/bmc-mock:nico-local-cefabca687c5-vm1"
}

variable "nico_dpu_bmc_firmware" {
  type    = string
  default = "BF-25.10-20"
  validation {
    condition     = can(regex("^[A-Za-z0-9_./,:=@-]+$", var.nico_dpu_bmc_firmware))
    error_message = "The nico_dpu_bmc_firmware value must be a non-empty firmware version without whitespace or shell metacharacters."
  }
}

variable "nico_dpu_uefi_firmware" {
  type    = string
  default = "4.13.2-12-g943a91640d"
  validation {
    condition     = can(regex("^[A-Za-z0-9_./,:=@-]+$", var.nico_dpu_uefi_firmware))
    error_message = "The nico_dpu_uefi_firmware value must be a non-empty firmware version without whitespace or shell metacharacters."
  }
}

variable "nico_dpu_cec_firmware" {
  type    = string
  default = "00.02.0195.0000_n02"
  validation {
    condition     = can(regex("^[A-Za-z0-9_./,:=@-]+$", var.nico_dpu_cec_firmware))
    error_message = "The nico_dpu_cec_firmware value must be a non-empty firmware version without whitespace or shell metacharacters."
  }
}

variable "nico_dpu_nic_firmware" {
  type    = string
  default = "32.47.2682"
  validation {
    condition     = can(regex("^[A-Za-z0-9_./,:=@-]+$", var.nico_dpu_nic_firmware))
    error_message = "The nico_dpu_nic_firmware value must be a non-empty firmware version without whitespace or shell metacharacters."
  }
}

variable "vm_parent_url" { type = string }
variable "vm_parent_checksum" { type = string }
variable "vm_parent_virtual_size_bytes" { type = string }

source "qemu" "bmc" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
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
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-local-bmc-image\nlocal-hostname: nico-local-bmc\n"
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
    destination = "/tmp/nico-local-defaults"
    content     = <<-ENVIRONMENT
      BMC_MOCK_IMAGE='${var.nico_bmc_image}'
      BMC_HARDWARE_PROFILE='hpe_proliant_dl380a_gen11'
      BMC_DPU_COUNT='1'
      BMC_DPU_BMC_FIRMWARE='${var.nico_dpu_bmc_firmware}'
      BMC_DPU_UEFI_FIRMWARE='${var.nico_dpu_uefi_firmware}'
      BMC_DPU_CEC_FIRMWARE='${var.nico_dpu_cec_firmware}'
      BMC_DPU_NIC_FIRMWARE='${var.nico_dpu_nic_firmware}'
    ENVIRONMENT
  }
  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }
  provisioner "file" {
    source      = "interface-discovery.sh"
    destination = "/tmp/vm-interface-discovery"
  }
  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo install -d -m 0755 /etc/vm",
      "sudo install -m 0644 /tmp/nico-local-defaults /etc/vm/nico-local-defaults",
      "sudo install -m 0644 /tmp/vm-interface-discovery /usr/local/libexec/vm-interface-discovery",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/bmc/bmc.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "1"
      "vm.memory_mib" = "1024"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["curl", "--fail", "--silent", "--show-error", "--insecure", "https://127.0.0.1/redfish/v1/"], attempts = 100, interval = "4s", timeout = "3s" } })
    }
  }
}
