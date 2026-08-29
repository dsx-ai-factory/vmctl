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

variable "nico_repository" {
  type    = string
  default = "https://github.com/NVIDIA/infra-controller.git"
}

variable "nico_branch" {
  type    = string
  default = "main"
}

variable "nico_image_tag" {
  type    = string
  default = "nico-local"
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
  memory               = 24576
  cpus                 = 8
  cpu_model            = "max"
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "45m"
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
      disable_root: true
      ssh_pwauth: false
    CLOUD
  }
}

build {
  sources = ["source.qemu.control_plane"]

  provisioner "file" {
    destination = "/tmp/nico-local-build-defaults"
    content     = <<-ENVIRONMENT
      NICO_REPOSITORY='${var.nico_repository}'
      NICO_BRANCH='${var.nico_branch}'
      NICO_IMAGE_TAG='${var.nico_image_tag}'
    ENVIRONMENT
  }

  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/nico-local-first-boot"
  }

  provisioner "file" {
    source      = "prepare-runtime.sh"
    destination = "/tmp/nico-local-prepare-runtime"
  }

  provisioner "file" {
    source      = "unseal-vault.sh"
    destination = "/tmp/nico-local-unseal-vault"
  }

  provisioner "file" {
    source      = "vault-unseal.service"
    destination = "/tmp/nico-local-vault-unseal.service"
  }

  provisioner "file" {
    source      = "metallb-config.yaml"
    destination = "/tmp/nico-local-metallb-config"
  }

  provisioner "file" {
    source      = "prepare-core-values.py"
    destination = "/tmp/nico-local-prepare-core-values"
  }

  provisioner "file" {
    source      = "prepare-prereqs-values.py"
    destination = "/tmp/nico-local-prepare-prereqs-values"
  }

  provisioner "file" {
    source      = "prepare-keycloak.py"
    destination = "/tmp/nico-local-prepare-keycloak"
  }

  provisioner "file" {
    source      = "unbound.Dockerfile"
    destination = "/tmp/nico-local-unbound-Dockerfile"
  }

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

  provisioner "file" {
    source      = "../build-arm64-nico.sh"
    destination = "/tmp/nico-local-build-arm64"
  }

  provisioner "file" {
    source      = "../../../library/bmc/bmc-mock/build.sh"
    destination = "/tmp/nico-local-bmc-mock-build"
  }

  provisioner "file" {
    source      = "../../../library/bmc/bmc-mock/source.env"
    destination = "/tmp/nico-local-bmc-mock-source.env"
  }

  provisioner "file" {
    source      = "../../../library/bmc/bmc-mock/configurable-dpu-firmware.patch"
    destination = "/tmp/nico-local-bmc-mock-configurable-dpu-firmware.patch"
  }

  provisioner "file" {
    source      = "../build-dhcp-server.sh"
    destination = "/tmp/nico-local-build-dhcp-server"
  }

  provisioner "file" {
    source      = "../build-dpu-agent.sh"
    destination = "/tmp/nico-local-build-dpu-agent"
  }

  provisioner "file" {
    source      = "../arm64-services.Dockerfile"
    destination = "/tmp/arm64-services.Dockerfile"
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
