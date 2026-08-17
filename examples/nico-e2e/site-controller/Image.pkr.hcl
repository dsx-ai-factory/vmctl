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

locals {
  k3s_version               = "v1.36.3+k3s1"
  k3s_sha256                = "2f98a9f8fe5782479ee2d54e70a1b10a7f6fd4cae8d38ed3098452dc6eed76b5"
  k3s_install_script_sha256 = "46177d4c99440b4c0311b67233823a8e8a2fc09693f6c89af1a7161e152fbfad"
}

source "qemu" "site-controller" {
  iso_url          = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum     = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image       = true
  accelerator      = "kvm"
  headless         = true
  format           = "qcow2"
  disk_size        = "40G"
  output_directory = "output/site-controller"
  vm_name          = "site-controller.qcow2"
  memory           = 4096
  cpus             = 2

  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"

  cd_label = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-site-controller-image\nlocal-hostname: site-controller\n"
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
  sources = ["source.qemu.site-controller"]

  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }

  provisioner "file" {
    destination = "/tmp/90-vm.yaml"
    content     = <<-NETPLAN
      network:
        version: 2
        ethernets:
          enp0s3:
            dhcp4: true
    NETPLAN
  }

  provisioner "file" {
    destination = "/tmp/90-kubernetes.conf"
    content     = <<-SYSCTL
      net.bridge.bridge-nf-call-iptables=1
      net.bridge.bridge-nf-call-ip6tables=1
      net.ipv4.ip_forward=1
    SYSCTL
  }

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

  provisioner "shell" {
    environment_vars = [
      "K3S_VERSION=${local.k3s_version}",
      "K3S_SHA256=${local.k3s_sha256}",
      "K3S_INSTALL_SCRIPT_SHA256=${local.k3s_install_script_sha256}"
    ]
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y ca-certificates curl socat",
      "curl -fsSL https://github.com/k3s-io/k3s/releases/download/v1.36.3%2Bk3s1/k3s -o /tmp/k3s",
      "echo \"$K3S_SHA256  /tmp/k3s\" | sha256sum -c -",
      "sudo install -m 0755 /tmp/k3s /usr/local/bin/k3s",
      "curl -fsSL https://raw.githubusercontent.com/k3s-io/k3s/v1.36.3%2Bk3s1/install.sh -o /tmp/k3s-install.sh",
      "echo \"$K3S_INSTALL_SCRIPT_SHA256  /tmp/k3s-install.sh\" | sha256sum -c -",
      "sudo install -d -m 0755 /usr/local/libexec",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0755 /tmp/k3s-install.sh /usr/local/libexec/k3s-install.sh",
      "printf 'overlay\\nbr_netfilter\\n' | sudo tee /etc/modules-load.d/kubernetes.conf >/dev/null",
      "sudo modprobe overlay",
      "sudo modprobe br_netfilter",
      "sudo install -m 0644 /tmp/90-kubernetes.conf /etc/sysctl.d/90-kubernetes.conf",
      "sudo sysctl --system >/dev/null",
      "sudo swapoff -a",
      "sudo sed -ri '/[[:space:]]swap[[:space:]]/ s/^/#/' /etc/fstab",
      "sudo install -m 0644 /tmp/90-vm.yaml /etc/netplan/90-vm.yaml",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl enable vm-vsock-ssh.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/site-controller/site-controller.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "2"
      "vm.memory_mib" = "4096"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["test", "-f", "/run/vm-nico-site-controller-ready"], attempts = 100, interval = "5s", timeout = "3s" } })
    }
  }
}
