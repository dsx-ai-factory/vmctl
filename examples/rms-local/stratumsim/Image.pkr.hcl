# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

packer {
  required_version = ">= 1.14.0"
  required_plugins {
    qemu = { version = "= 1.1.5", source = "github.com/hashicorp/qemu" }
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

variable "stratum_source" {
  type = string
}

locals {
  ubuntu_image_url      = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  ubuntu_image_sha256   = "9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  stratum_repository    = "ssh://git@gitlab-master.nvidia.com:12051/dcgm/stratum/stratum.git"
  stratum_revision      = trimspace(file("${var.stratum_source}/.lab-source-revision"))
  cargo_lock_sha256     = sha256(file("${var.stratum_source}/Cargo.lock"))
  rust_toolchain_sha256 = sha256(file("${var.stratum_source}/rust-toolchain.toml"))
  cargo_build_command   = "CARGO_BUILD_JOBS=4 CARGO_INCREMENTAL=0 CARGO_PROFILE_RELEASE_CODEGEN_UNITS=8 CARGO_PROFILE_RELEASE_LTO=thin cargo build --release --locked -p stratumsim --bin stratumsim -p stratumsimctl --bin stratumsimctl"
}

source "qemu" "stratumsim" {
  iso_url              = local.ubuntu_image_url
  iso_checksum         = "sha256:${local.ubuntu_image_sha256}"
  disk_image           = true
  accelerator          = "kvm"
  cpu_model            = "host"
  headless             = true
  format               = "qcow2"
  disk_size            = "24G"
  output_directory     = "output/image"
  vm_name              = "stratumsim.qcow2"
  memory               = 12288
  cpus                 = 8
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "10m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-rms-local-stratumsim-image\nlocal-hostname: rms-local-stratumsim\n"
    "user-data" = <<-CLOUD
      #cloud-config
      users:
        - name: vm
          groups: [adm, sudo]
          shell: /bin/bash
          sudo: ALL=(ALL) NOPASSWD:ALL
          ssh_authorized_keys: [${var.vm_ssh_authorized_key}]
      disable_root: true
      ssh_pwauth: false
    CLOUD
  }
}

build {
  sources = ["source.qemu.stratumsim"]

  provisioner "shell" {
    inline = ["mkdir -p /var/tmp/stratum"]
  }
  provisioner "file" {
    source      = "${var.stratum_source}/"
    destination = "/var/tmp/stratum/"
  }
  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/rms-local-first-boot"
  }
  provisioner "file" {
    source      = "configure-device.py"
    destination = "/tmp/rms-local-configure-device"
  }
  provisioner "file" {
    source      = "ready.sh"
    destination = "/tmp/rms-local-ready"
  }
  provisioner "file" {
    source      = "finalize-inventory.py"
    destination = "/tmp/rms-local-finalize-inventory"
  }
  provisioner "file" {
    source      = "verify-inventory.py"
    destination = "/tmp/rms-local-verify-inventory"
  }
  provisioner "file" {
    destination = "/tmp/rms-local-build-inventory.json"
    content = jsonencode({
      schema_version = 1
      source = {
        component             = "stratumsim"
        repository            = local.stratum_repository
        revision              = local.stratum_revision
        cargo_lock_sha256     = local.cargo_lock_sha256
        rust_toolchain_sha256 = local.rust_toolchain_sha256
      }
      build = {
        command = local.cargo_build_command
      }
      base_image = {
        url    = local.ubuntu_image_url
        sha256 = local.ubuntu_image_sha256
      }
      executables = [
        { name = "stratumsim", path = "/usr/local/bin/stratumsim", origin = "stratum source", version_args = ["--version"] },
        { name = "stratumsimctl", path = "/usr/local/bin/stratumsimctl", origin = "stratum source", version_args = ["--version"] },
        { name = "vm-first-boot", path = "/usr/local/libexec/vm-first-boot", origin = "vm rms-local recipe" },
        { name = "rms-local-configure-device", path = "/usr/local/libexec/rms-local-configure-device", origin = "vm rms-local recipe" },
        { name = "rms-local-ready", path = "/usr/local/libexec/rms-local-ready", origin = "vm rms-local recipe" },
        { name = "rms-local-verify-inventory", path = "/usr/local/libexec/rms-local-verify-inventory", origin = "vm rms-local recipe" }
      ]
      os_packages = {
        path = "/usr/share/rms-local/os-packages.tsv"
      }
    })
  }
  provisioner "file" {
    destination = "/tmp/vm-vsock-ssh.service"
    content     = <<-UNIT
      [Unit]
      After=ssh.service
      Requires=ssh.service
      [Service]
      ExecStart=/usr/bin/socat VSOCK-LISTEN:22,reuseaddr,fork TCP:127.0.0.1:2222
      Restart=always
      [Install]
      WantedBy=multi-user.target
    UNIT
  }
  provisioner "file" {
    destination = "/tmp/stratumsim.service"
    content     = <<-UNIT
      [Unit]
      After=network-online.target
      Wants=network-online.target
      [Service]
      Environment=SIMULATOR_API_PORT=8080
      ExecStart=/usr/local/bin/stratumsim --db-mode memory --config /etc/rms-local/device.yaml
      Restart=always
      RestartSec=2
      [Install]
      WantedBy=multi-user.target
    UNIT
  }
  provisioner "file" {
    destination = "/tmp/rms-local-stratumsim-ready.service"
    content     = <<-UNIT
      [Unit]
      Requires=stratumsim.service
      After=stratumsim.service
      [Service]
      Type=oneshot
      ExecStart=/usr/local/libexec/rms-local-ready
      RemainAfterExit=yes
      [Install]
      WantedBy=multi-user.target
    UNIT
  }
  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "test \"$(cat /var/tmp/stratum/.lab-source-revision)\" = '${local.stratum_revision}'",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y build-essential ca-certificates clang cmake curl jq libssl-dev libssl3 libudev-dev libudev1 mold nftables openssh-client pkg-config protobuf-compiler python3-minimal socat",
      "curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y --profile minimal --default-toolchain 1.96.0",
      "cd /var/tmp/stratum && CARGO_BUILD_JOBS=4 CARGO_INCREMENTAL=0 CARGO_PROFILE_RELEASE_CODEGEN_UNITS=8 CARGO_PROFILE_RELEASE_LTO=thin /home/vm/.cargo/bin/cargo build --release --locked -p stratumsim --bin stratumsim -p stratumsimctl --bin stratumsimctl",
      "cd /var/tmp/stratum && /home/vm/.cargo/bin/rustc --version --verbose > /tmp/rms-local-rustc-version && /home/vm/.cargo/bin/cargo --version --verbose > /tmp/rms-local-cargo-version",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo rm -f /etc/netplan/50-cloud-init.yaml",
      "sudo systemctl mask systemd-networkd-wait-online.service",
      "sudo install -d -m 0755 /usr/local/bin /usr/local/libexec /etc/rms-local /etc/ssh/sshd_config.d /usr/share/rms-local",
      "sudo install -m 0755 /var/tmp/stratum/target/release/stratumsim /usr/local/bin/stratumsim",
      "sudo install -m 0755 /var/tmp/stratum/target/release/stratumsimctl /usr/local/bin/stratumsimctl",
      "sudo install -m 0755 /tmp/rms-local-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0755 /tmp/rms-local-configure-device /usr/local/libexec/rms-local-configure-device",
      "sudo install -m 0755 /tmp/rms-local-ready /usr/local/libexec/rms-local-ready",
      "sudo install -m 0755 /tmp/rms-local-verify-inventory /usr/local/libexec/rms-local-verify-inventory",
      "sudo install -m 0644 /tmp/stratumsim.service /etc/systemd/system/stratumsim.service",
      "sudo install -m 0644 /tmp/rms-local-stratumsim-ready.service /etc/systemd/system/rms-local-stratumsim-ready.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "printf 'Port 2222\\nListenAddress 127.0.0.1\\n' | sudo tee /etc/ssh/sshd_config.d/99-vm-vsock.conf >/dev/null",
      "sudo systemctl disable ssh.socket >/dev/null 2>&1 || true",
      "sudo systemctl enable ssh.service vm-vsock-ssh.service nftables.service",
      "cd / && rm -rf /var/tmp/stratum /home/vm/.cargo /home/vm/.rustup",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get purge -y build-essential clang cmake libssl-dev libudev-dev mold pkg-config protobuf-compiler",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get autoremove -y",
      "sudo apt-get clean",
      "dpkg-query -W -f='$${binary:Package}\\t$${Version}\\t$${Architecture}\\n' | LC_ALL=C sort | sudo tee /usr/share/rms-local/os-packages.tsv >/dev/null",
      "sudo python3 /tmp/rms-local-finalize-inventory /tmp/rms-local-build-inventory.json /tmp/rms-local-rustc-version /tmp/rms-local-cargo-version /usr/share/rms-local/build-inventory.json",
      "sudo /usr/local/libexec/rms-local-verify-inventory",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }
  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path" = "output/image/stratumsim.qcow2", "vm.format" = "qcow2", "vm.arch" = "x86_64",
      "vm.cpus" = "2", "vm.memory_mib" = "2048", "vm.ssh_user" = "vm",
      "vm.probes"                 = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["test", "-f", "/run/rms-local/ready"], attempts = 100, interval = "3s", timeout = "3s" } })
      "rms.stratum_repository"    = local.stratum_repository
      "rms.stratum_revision"      = local.stratum_revision
      "rms.cargo_lock_sha256"     = local.cargo_lock_sha256
      "rms.binary_inventory_path" = "/usr/share/rms-local/build-inventory.json"
    }
  }
}
