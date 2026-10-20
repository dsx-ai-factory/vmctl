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

variable "vm_ssh_authorized_key" {
  type      = string
  sensitive = true
}

variable "vm_ssh_private_key_file" {
  type      = string
  sensitive = true
}

variable "netris_accelerator" {
  type = string
  default = "tcg"
  validation {
    condition = contains(["kvm", "tcg"], var.netris_accelerator)
    error_message = "Select kvm or tcg."
  }
}
variable "netris_cpu_model" {
  type = string
  default = "max"
}
source "qemu" "worker" {
  iso_url              = "https://cloud-images.ubuntu.com/jammy/current/jammy-server-cloudimg-amd64.img"
  iso_checksum         = "file:https://cloud-images.ubuntu.com/jammy/current/SHA256SUMS"
  disk_image           = true
  accelerator          = var.netris_accelerator
  cpu_model            = var.netris_cpu_model
  qemu_binary          = "qemu-system-x86_64"
  machine_type         = "q35"
  headless             = true
  format               = "qcow2"
  disk_size            = "100G"
  output_directory     = "output/netris-controller"
  vm_name              = "netris-controller.qcow2"
  memory               = 8192
  cpus                 = 8
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "45m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-netris-controller\nlocal-hostname: netris-controller\n"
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
  sources = ["source.qemu.worker"]

  provisioner "file" {
    destination = "/tmp/vm-vsock-ssh.service"
    content     = <<-UNIT
      [Unit]
      Description=Bridge VM vsock to local SSH
      After=ssh.service
      Requires=ssh.service

      [Service]
      ExecStart=/usr/bin/socat VSOCK-LISTEN:22,reuseaddr,fork TCP:127.0.0.1:22
      Restart=always

      [Install]
      WantedBy=multi-user.target
    UNIT
  }

  provisioner "file" {
    source = "inputs/netris_installer_file"
    destination = "/tmp/netris-installer.sh"
  }
  provisioner "file" {
    source = "bootstrap.sh"
    destination = "/tmp/netris-bootstrap"
  }
  provisioner "file" {
    source = "netris-bootstrap.service"
    destination = "/tmp/netris-bootstrap.service"
  }
  provisioner "file" {
    source = "ready.sh"
    destination = "/tmp/netris-ready"
  }
  provisioner "file" {
    source = "cache-software.py"
    destination = "/tmp/cache-software.py"
  }
  provisioner "file" {
    source = "lab-post-renderer.py"
    destination = "/tmp/netris-lab-post-renderer.py"
  }
  provisioner "file" {
    source = "lab-monitor-plugins.conf"
    destination = "/tmp/netris-lab-monitor-plugins.conf"
  }
  provisioner "file" {
    source = "bootstrap-helm.py"
    destination = "/tmp/bootstrap-helm.py"
  }
  provisioner "file" {
    source = "lab-values.yaml"
    destination = "/tmp/netris-lab-values.yaml"
  }
  provisioner "file" {
    source = "traefik.yaml"
    destination = "/tmp/netris-traefik.yaml"
  }
  provisioner "file" {
    source = "apply-license.py"
    destination = "/tmp/apply-license.py"
  }
  provisioner "file" {
    source = "apply-license.sh"
    destination = "/tmp/apply-license.sh"
  }
  provisioner "file" {
    source = "netris-license.service"
    destination = "/tmp/netris-license.service"
  }
  provisioner "file" {
    source = "configure-network.sh"
    destination = "/tmp/netris-configure-network.sh"
  }
  provisioner "file" {
    source = "netris-network.service"
    destination = "/tmp/netris-network.service"
  }
  provisioner "file" {
    source = "inputs/netris_management_dns"
    destination = "/tmp/netris-configure-management-dns.py"
  }
  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y ca-certificates curl python3 python3-yaml skopeo zstd socat",
      "sudo systemctl disable --now apt-daily.timer apt-daily-upgrade.timer",
      "sudo install -d -m 0755 /usr/local/libexec/netris",
      "echo '41f81254355c1542fb2f89f5e9198514a17bbe2b509c5b7187e4527fbf7d633a  /tmp/netris-installer.sh' | sha256sum -c -",
      "sudo install -m 0755 /tmp/netris-installer.sh /usr/local/libexec/netris/installer.sh",
      "sudo install -m 0644 /tmp/netris-traefik.yaml /usr/local/libexec/netris/traefik.yaml",
      "sudo install -m 0644 /tmp/netris-lab-values.yaml /usr/local/libexec/netris/lab-values.yaml",
      "sudo install -m 0755 /tmp/netris-lab-post-renderer.py /usr/local/libexec/netris/lab-post-renderer.py",
      "sudo install -m 0644 /tmp/netris-lab-monitor-plugins.conf /usr/local/libexec/netris/lab-monitor-plugins.conf",
      "sudo install -m 0755 /tmp/bootstrap-helm.py /usr/local/libexec/netris/bootstrap-helm.py",
      "sudo python3 /tmp/cache-software.py",
      "sudo install -m 0755 /tmp/netris-bootstrap /usr/local/libexec/netris/bootstrap.sh",
      "sudo install -m 0755 /tmp/netris-ready /usr/local/libexec/netris/ready.sh",
      "sudo install -m 0644 /tmp/netris-bootstrap.service /etc/systemd/system/netris-bootstrap.service",
      "sudo install -m 0755 /tmp/netris-configure-network.sh /usr/local/libexec/netris/configure-network.sh",
      "sudo install -m 0644 /tmp/netris-configure-management-dns.py /usr/local/libexec/netris/configure-management-dns.py",
      "sudo install -m 0644 /tmp/netris-network.service /etc/systemd/system/netris-network.service",
      "sudo install -d /etc/systemd/system/k3s.service.d",
      "printf '[Unit]\nRequires=netris-network.service\nAfter=netris-network.service\n' | sudo tee /etc/systemd/system/k3s.service.d/60-netris-network.conf >/dev/null",
      "sudo systemctl enable netris-network.service netris-bootstrap.service",
      "sudo install -m 0755 /tmp/apply-license.sh /usr/local/libexec/netris/apply-license.sh",
      "sudo install -m 0644 /tmp/apply-license.py /usr/local/libexec/netris/apply-license.py",
      "sudo install -m 0644 /tmp/netris-license.service /etc/systemd/system/netris-license.service",
      "sudo systemctl enable netris-license.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl enable vm-vsock-ssh.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }
}

locals {
  vm_format     = "qcow2"
  vm_arch       = "x86_64"
  vm_cpus       = "4"
  vm_memory_mib = "8192"
  vm_ssh_user   = "vm"
  vm_probes     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["sudo", "/usr/local/libexec/netris/ready.sh"], attempts = 100, interval = "60s", timeout = "30s" } })
}
