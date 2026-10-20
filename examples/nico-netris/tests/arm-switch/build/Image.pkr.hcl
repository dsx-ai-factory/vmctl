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
  host_is_aarch64 = var.nico_host_arch == "aarch64"
  vm_from         = var.image_parent
}

variable "image_parent" {
  type = string
  default = "library/ubuntu-24.04-arm64:latest"
}

variable "nico_host_arch" {
  type    = string
  default = "aarch64"
  validation {
    condition     = var.nico_host_arch == "aarch64"
    error_message = "The ARM software switch image requires an aarch64 host."
  }
}

variable "skip_dependencies" {
  type = bool
  default = false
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

source "qemu" "host_os" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = local.host_is_aarch64 ? "qemu-system-aarch64" : "qemu-system-x86_64"
  accelerator          = "kvm"
  machine_type         = local.host_is_aarch64 ? "virt" : "q35"
  cpu_model            = "host"
  efi_boot             = local.host_is_aarch64
  efi_firmware_code    = local.host_is_aarch64 ? "/usr/share/AAVMF/AAVMF_CODE.fd" : null
  efi_firmware_vars    = local.host_is_aarch64 ? "/usr/share/AAVMF/AAVMF_VARS.fd" : null
  efi_drop_efivars     = local.host_is_aarch64
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_discard         = "unmap"
  disk_detect_zeroes   = "unmap"
  disk_size            = "20G"
  output_directory     = "output/arm-switch"
  vm_name              = "arm-switch.qcow2"
  memory               = 4096
  cpus                 = 2
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-netris-arm-switch\nlocal-hostname: netris-arm-switch\n"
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
  sources = ["source.qemu.host_os"]
  provisioner "shell" {
    inline = ["mkdir -p /tmp/arm-switch-runtime"]
  }
  provisioner "file" {
    sources = ["evpn-gateway.py", "netris-evpn-gateway.service", "netris-evpn-gateway.timer", "install-evpn-gateway.sh", "nvue-prototype.py", "nvue-apply-prototype.py", "boot-native.py", "nv-launcher.c", "build-launcher.sh",
      "run-agent-probe.py", "run-monitor.py", "check-native.py", "arm-monitor.ini",
      "netris-native-restore.service", "netris-arm-agent.service", "netris-arm-agent.timer",
      "netris-arm-monitor.service", "install-runtime.sh", "prepare-image.py", "configure-switch.py"]
    destination = "/tmp/arm-switch-runtime/"
  }
  provisioner "file" {
    source = "inputs/payload"
    destination = "/tmp/arm-payload"
  }
  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "cd /tmp/arm-payload && sha256sum -c SHA256SUMS",
      "sudo install -D -m 644 /tmp/arm-payload/SHA256SUMS /usr/share/vm-netris-switch/payload-sha256sums",
      var.skip_dependencies ? "true" : "sudo env DEBIAN_FRONTEND=noninteractive dpkg -i /tmp/arm-payload/packages/*.deb",
      "sudo tar -C / -xf /tmp/arm-payload/runtime.tar",
      "sudo dpkg-deb -x /tmp/arm-payload/agent.deb /tmp/netris-vendor",
      "sudo install -m 755 /tmp/netris-vendor/opt/netris/bin/telescope /opt/netris/bin/telescope",
      "sudo mkdir -p /opt/netris/cert",
      "sudo install -m 644 /tmp/netris-vendor/opt/netris/cert/service.pem /opt/netris/cert/service.pem",
      "sudo apt-get update",
      "sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends gcc libc6-dev",
      "sudo sh /tmp/arm-switch-runtime/build-launcher.sh",
      "sudo bash /tmp/arm-switch-runtime/install-runtime.sh",
      "sudo python3 /tmp/arm-switch-runtime/prepare-image.py",
      "sudo rm -rf /tmp/arm-payload /tmp/netris-vendor /tmp/arm-switch-runtime"
    ]
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = var.nico_host_arch
  vm_cpus       = "2"
  vm_memory_mib = "4096"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm" } })
}
