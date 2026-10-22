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
  bmc_is_aarch64 = var.nico_bmc_arch == "aarch64"
  vm_from        = local.bmc_is_aarch64 ? "library/bmc-arm64:latest" : "library/bmc-amd64:latest"
}

variable "nico_version" {
  type = string
  default = "5bd234db9575ebb88bcc0b12a37c1c7c1e072575"
  validation {
    condition = can(regex("^[0-9a-f]{40}$", var.nico_version))
    error_message = "NICo installer source must be pinned to a full commit SHA."
  }
}

variable "nico_bmc_arch" {
  type    = string
  default = "x86_64"
  validation {
    condition     = contains(["x86_64", "aarch64"], var.nico_bmc_arch)
    error_message = "NICo BMC architecture must be x86_64 or aarch64."
  }
}

variable "vm_ssh_authorized_key" {
  type = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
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

variable "nico_dpu_bsp_firmware" {
  type    = string
  default = "4.13.2"
  validation {
    condition     = can(regex("^[A-Za-z0-9_./,:=@-]+$", var.nico_dpu_bsp_firmware))
    error_message = "The nico_dpu_bsp_firmware value must be a non-empty firmware version without whitespace or shell metacharacters."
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

variable "vm_accelerator" {
  type    = string
  default = "tcg"
}

variable "vm_cpu_model" {
  type    = string
  default = "qemu64"
}

source "qemu" "bmc" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = local.bmc_is_aarch64 ? "qemu-system-aarch64" : "qemu-system-x86_64"
  accelerator          = var.vm_accelerator
  machine_type         = local.bmc_is_aarch64 ? "virt" : "q35"
  cpu_model            = var.vm_cpu_model
  efi_boot             = local.bmc_is_aarch64
  efi_firmware_code    = local.bmc_is_aarch64 ? "/usr/share/AAVMF/AAVMF_CODE.fd" : null
  efi_firmware_vars    = local.bmc_is_aarch64 ? "/usr/share/AAVMF/AAVMF_VARS.fd" : null
  efi_drop_efivars     = local.bmc_is_aarch64
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_size            = "80G"
  output_directory     = "output/bmc"
  vm_name              = "bmc.qcow2"
  memory               = 8192
  cpus                 = 4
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
    source      = "inputs/go-source"
    destination = "/tmp/"
  }
  provisioner "file" {
    source      = "build-go-tools.sh"
    destination = "/tmp/build-go-tools.sh"
  }

  provisioner "file" {
    destination = "/tmp/nico-local-defaults"
    content     = <<-ENVIRONMENT
      BMC_HARDWARE_PROFILE='hpe_proliant_dl380a_gen11'
      BMC_DPU_COUNT='1'
      BMC_DPU_BMC_FIRMWARE='${var.nico_dpu_bmc_firmware}'
      BMC_DPU_UEFI_FIRMWARE='${var.nico_dpu_uefi_firmware}'
      BMC_DPU_BSP_FIRMWARE='${var.nico_dpu_bsp_firmware}'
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
  provisioner "file" {
    source = "installer"
    destination = "/tmp/installer-source"
  }
  provisioner "file" {
    source = "build-installer-template.sh"
    destination = "/tmp/build-installer-template.sh"
  }
  provisioner "file" {
    source = "run-proxy.sh"
    destination = "/tmp/nico-local-run-bmc-proxy"
  }
  provisioner "file" {
    source = "nico-local-bmc-proxy.service"
    destination = "/tmp/nico-local-bmc-proxy.service"
  }
  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo bash /tmp/build-go-tools.sh",
      "sudo env NICO_REVISION=${var.nico_version} bash /tmp/build-installer-template.sh /tmp/installer-source /tmp/dpu-installer-template.img",
      "sudo install -d -m 0755 /etc/vm",
      "sudo install -m 0644 /tmp/nico-local-defaults /etc/vm/nico-local-defaults",
      "sudo install -m 0644 /tmp/vm-interface-discovery /usr/local/libexec/vm-interface-discovery",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo test -s /tmp/dpu-installer-template.img",
      "sudo test -s /tmp/nico-local-bmc-proxy",
      "sudo install -d -m 0755 /usr/share/nico-local/boot-artifacts",
      "sudo install -m 0644 /tmp/dpu-installer-template.img /usr/share/nico-local/boot-artifacts/dpu-installer-template.img",
      "sudo install -m 0755 /tmp/nico-local-bmc-proxy /usr/local/libexec/nico-local-bmc-proxy",
      "sudo install -m 0755 /tmp/nico-local-run-bmc-proxy /usr/local/libexec/nico-local-run-bmc-proxy",
      "sudo install -m 0644 /tmp/nico-local-bmc-proxy.service /etc/systemd/system/nico-local-bmc-proxy.service",
      "sudo rm -f /tmp/dpu-installer-template.img /tmp/nico-local-bmc-proxy /tmp/nico-local-run-bmc-proxy /tmp/nico-local-bmc-proxy.service",
      "sudo rm -rf /tmp/go-source /tmp/vmctl-go-cache /tmp/build-go-tools.sh /tmp/build-installer-template.sh /tmp/installer-source /tmp/nico-local-firmware-installer /tmp/nico-local-installer-media",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

}

locals {
  vm_format     = "qcow2"
  vm_arch       = var.nico_bmc_arch
  vm_cpus       = "1"
  vm_memory_mib = "1024"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["curl", "--fail", "--silent", "--show-error", "--insecure", "https://127.0.0.1/redfish/v1/"], attempts = 100, interval = "4s", timeout = "3s" } })
}
