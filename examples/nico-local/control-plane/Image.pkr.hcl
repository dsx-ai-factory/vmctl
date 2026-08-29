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
  vm_from = "library/nico"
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

source "qemu" "control_plane" {
  iso_url              = var.vm_parent_url
  iso_checksum         = var.vm_parent_checksum
  disk_image           = true
  headless             = true
  format               = "qcow2"
  use_backing_file     = true
  skip_compaction      = true
  disk_discard         = "unmap"
  disk_detect_zeroes   = "unmap"
  disk_size            = "220G"
  output_directory     = "output/control-plane"
  vm_name              = "control-plane.qcow2"
  memory               = 8192
  cpus                 = 4
  cpu_model            = "max"
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "30m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-local-control-plane-build\nlocal-hostname: nico-control-plane\n"
    "user-data" = <<-CLOUD
      #cloud-config
      users:
        - name: vm
          groups: [adm, sudo]
          shell: /bin/bash
          sudo: ALL=(ALL) NOPASSWD:ALL
          ssh_authorized_keys:
            - ${var.vm_ssh_authorized_key}
      write_files:
        - path: /etc/vm/environment
          owner: root:root
          permissions: '0600'
          content: |
            NICO_CONFIGURE_RUNTIME=false
      disable_root: true
      ssh_pwauth: false
    CLOUD
  }
}

build {
  sources = ["source.qemu.control_plane"]

  provisioner "file" {
    source      = "build-pxe-artifacts.sh"
    destination = "/tmp/nico-local-build-pxe-artifacts"
  }

  provisioner "file" {
    source      = "../boot-artifacts/Dockerfile"
    destination = "/tmp/nico-local-pxe-Dockerfile"
  }

  provisioner "file" {
    source      = "../boot-artifacts/dhcp.network"
    destination = "/tmp/nico-local-pxe-dhcp.network"
  }

  provisioner "file" {
    source      = "../boot-artifacts/disk-imaging.sh"
    destination = "/tmp/nico-local-pxe-disk-imaging"
  }

  provisioner "file" {
    source      = "../cmd/nico-local-tftpd/main.go"
    destination = "/tmp/nico-local-tftpd.go"
  }

  provisioner "file" {
    source      = "../attach-nico.sh"
    destination = "/tmp/nico-local-attach"
  }

  provisioner "file" {
    source      = "../detach-nico.sh"
    destination = "/tmp/nico-local-detach"
  }

  provisioner "file" {
    source      = "../seed-credentials.sh"
    destination = "/tmp/nico-local-seed-credentials"
  }

  provisioner "file" {
    source      = "../provision.sh"
    destination = "/tmp/nico-local-provision"
  }

  provisioner "file" {
    source      = "provision-lab.sh"
    destination = "/tmp/nico-local-provision-lab"
  }

  provisioner "file" {
    source      = "../k8s/networks.yaml"
    destination = "/tmp/nico-local-networks.yaml"
  }

  provisioner "file" {
    source      = "../k8s/dhcp-relay.yaml"
    destination = "/tmp/nico-local-dhcp-relay.yaml"
  }

  provisioner "file" {
    source      = "../k8s/pxe-patch.json"
    destination = "/tmp/nico-local-pxe-patch.json"
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "provision.sh"
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/control-plane/control-plane.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "8"
      "vm.memory_mib" = "16384"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", timeout = "30s", user = "vm", command = ["sh", "-ceu", "test -d /var/lib/vm/nico-last-cert-refresh; test ! -d /var/lib/vm/nico-cert-refresh; /snap/bin/microk8s status --wait-ready >/dev/null; test \"$(/snap/bin/microk8s kubectl get nodes -o name)\" = node/nico-control-plane; /snap/bin/microk8s kubectl rollout status deployment/nico-api -n nico-system --timeout=10s >/dev/null; /snap/bin/microk8s kubectl rollout status deployment/nico-rest-api -n nico-rest --timeout=10s >/dev/null"], attempts = 100, interval = "20s" } })
    }
  }
}
