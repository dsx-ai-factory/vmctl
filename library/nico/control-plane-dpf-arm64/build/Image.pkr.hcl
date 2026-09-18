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
  vm_name = "library/nico-dpf-arm64"
  vm_from = "library/nico-images-arm64:latest"
  vm_input_paths = [
    "nico/control-plane/configure-runtime.service",
    "nico/control-plane/configure-runtime.sh",
    "nico/control-plane/configure-topology.sh",
    "nico/control-plane/first-boot.sh",
    "nico/control-plane/install-prerequisites.sh",
    "nico/control-plane/record-network-state.sh",
    "nico/control-plane/metallb-config.yaml",
    "nico/control-plane/prepare-certificate-refresh.sh",
    "nico/control-plane/preload-core-image.sh",
    "nico/control-plane/configure-api-rollout.sh",
    "nico/control-plane/prepare-core-values.py",
    "nico/control-plane/prepare-keycloak.py",
    "nico/control-plane/prepare-prereqs-values.py",
    "nico/control-plane/provision.sh",
    "nico/control-plane/refresh-certificates.sh",
    "nico/control-plane/topology.env",
    "nico/control-plane/unseal-vault.sh",
    "nico/control-plane/vault-unseal.service",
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

source "qemu" "nico_control_plane" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  qemu_binary          = "qemu-system-aarch64"
  accelerator          = var.vm_accelerator
  machine_type         = "virt"
  cpu_model            = var.vm_cpu_model
  efi_boot             = true
  efi_firmware_code    = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars    = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars     = true
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_discard         = "unmap"
  disk_detect_zeroes   = "unmap"
  disk_size            = "220G"
  output_directory     = "output/nico-dpf-arm64"
  vm_name              = "nico-dpf-arm64.qcow2"
  memory               = 32768
  cpus                 = 16
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "60m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-library-nico-dpf-arm64\nlocal-hostname: nico-control-plane\n"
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
  sources = ["source.qemu.nico_control_plane"]

  provisioner "file" {
    destination = "/tmp/nico-control-plane-defaults"
    content     = "NICO_PROVISIONING_MODE='dpf'\n"
  }

  provisioner "file" {
    source      = "../../control-plane/first-boot.sh"
    destination = "/tmp/vm-nico-first-boot"
  }

  provisioner "file" {
    source      = "../../control-plane/enable-bootstrap-token-auth.sh"
    destination = "/tmp/vm-nico-enable-bootstrap-token-auth"
  }

  provisioner "file" {
    source      = "../../control-plane/configure-runtime.sh"
    destination = "/tmp/vm-nico-configure-runtime"
  }

  provisioner "file" {
    source      = "../../control-plane/configure-runtime.service"
    destination = "/tmp/vm-nico-configure-runtime.service"
  }

  provisioner "file" {
    source      = "../../control-plane/configure-topology.sh"
    destination = "/tmp/vm-nico-configure-topology"
  }

  provisioner "file" {
    source      = "../../control-plane/prepare-certificate-refresh.sh"
    destination = "/tmp/vm-nico-prepare-certificate-refresh"
  }

  provisioner "file" {
    source      = "../../control-plane/refresh-certificates.sh"
    destination = "/tmp/vm-nico-refresh-certificates"
  }

  provisioner "file" {
    source      = "../../control-plane/unseal-vault.sh"
    destination = "/tmp/vm-nico-unseal-vault"
  }

  provisioner "file" {
    source      = "../../control-plane/vault-unseal.service"
    destination = "/tmp/vm-nico-vault-unseal.service"
  }

  provisioner "file" {
    source      = "../../control-plane/metallb-config.yaml"
    destination = "/tmp/nico-metallb-config"
  }

  provisioner "file" {
    source      = "../../control-plane/topology.env"
    destination = "/tmp/nico-topology.env"
  }

  provisioner "file" {
    source      = "../../control-plane/prepare-core-values.py"
    destination = "/tmp/nico-prepare-core-values"
  }

  provisioner "file" {
    source      = "../../control-plane/prepare-prereqs-values.py"
    destination = "/tmp/nico-prepare-prereqs-values"
  }

  provisioner "file" {
    source      = "../../control-plane/prepare-keycloak.py"
    destination = "/tmp/nico-prepare-keycloak"
  }

  provisioner "file" {
    source      = "../../control-plane/preload-core-image.sh"
    destination = "/tmp/nico-preload-core-image"
  }

  provisioner "file" {
    source      = "../../control-plane/configure-api-rollout.sh"
    destination = "/tmp/nico-configure-api-rollout"
  }

  provisioner "file" {
    source      = "../../control-plane/install-prerequisites.sh"
    destination = "/tmp/vm-nico-install-prerequisites"
  }

  provisioner "file" {
    source      = "../../control-plane/record-network-state.sh"
    destination = "/tmp/vm-nico-record-network-state"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "../../control-plane/provision.sh"
  }

}

locals {
  vm_format     = "qcow2"
  vm_arch       = "aarch64"
  vm_cpus       = "16"
  vm_memory_mib = "32768"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "ip -d link show dev nico-vm-admin | grep -q ' bridge '; ip -d link show dev nico-vm-fabric | grep -q ' bridge '; test -d /var/lib/vm/nico-last-cert-refresh; test ! -d /var/lib/vm/nico-cert-refresh; /snap/bin/microk8s status --wait-ready >/dev/null; test \"$(/snap/bin/microk8s kubectl get nodes -o name)\" = node/nico-control-plane; /snap/bin/microk8s kubectl rollout status deployment/nico-api -n nico-system --timeout=10s >/dev/null; /snap/bin/microk8s kubectl rollout status deployment/nico-rest-api -n nico-rest --timeout=10s >/dev/null"], attempts = 100, interval = "20s" } })
}
