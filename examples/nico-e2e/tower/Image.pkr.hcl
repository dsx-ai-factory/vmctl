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
  nico_git_url       = "https://github.com/NVIDIA/infra-controller.git"
  nico_git_revision  = "0838a985c3c4bcd2c38471ff85812f36882968ce"
  helm_version       = "v3.21.0"
  helm_sha256        = "0093eb572e3d2380f094df162ddb525e219249de88957afe24cfbb19632acd36"
  helmfile_version   = "v1.7.3"
  helmfile_sha256    = "23d7df593f704ab1709b3020c8c8083b1517c9e780b5010e756a7d36bd901552"
  k3s_version        = "v1.36.3+k3s1"
  k3s_sha256         = "2f98a9f8fe5782479ee2d54e70a1b10a7f6fd4cae8d38ed3098452dc6eed76b5"
}

source "qemu" "tower" {
  iso_url          = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum     = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image       = true
  accelerator      = "kvm"
  headless         = true
  format           = "qcow2"
  disk_size        = "20G"
  output_directory = "output/tower"
  vm_name          = "tower.qcow2"
  memory           = 4096
  cpus             = 2

  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"

  cd_label = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-tower-image\nlocal-hostname: nico-tower\n"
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
  sources = ["source.qemu.tower"]

  provisioner "file" {
    destination = "/tmp/90-vm.yaml"
    content     = <<-NETPLAN
      network:
        version: 2
        ethernets:
          enp0s3:
            addresses: [10.120.0.10/24]
            routes:
              - to: default
                via: 10.120.0.1
            nameservers:
              addresses: [10.120.0.1]
    NETPLAN
  }
  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/vm-first-boot"
  }
  provisioner "file" {
    source      = "deploy.sh"
    destination = "/tmp/nico-tower-deploy"
  }
  provisioner "file" {
    source      = "nico-vpc.sh"
    destination = "/tmp/nico-vpc"
  }
  provisioner "file" {
    source      = "nico-agent-enroll.sh"
    destination = "/tmp/nico-agent-enroll"
  }
  provisioner "file" {
    source      = "status.py"
    destination = "/tmp/nico-tower-status"
  }
  provisioner "file" {
    source      = "nico-tower-status.service"
    destination = "/tmp/nico-tower-status.service"
  }
  provisioner "file" {
    source      = "nico-tower-vsock.service"
    destination = "/tmp/nico-tower-vsock.service"
  }
  provisioner "file" {
    source      = "vm-vsock-ssh.service"
    destination = "/tmp/vm-vsock-ssh.service"
  }
  provisioner "file" {
    source      = "../values/metallb.yaml"
    destination = "/tmp/metallb.yaml"
  }
  provisioner "file" {
    source      = "../values/nico-core.yaml"
    destination = "/tmp/nico-core.yaml"
  }
  provisioner "file" {
    source      = "../values/vault.yaml"
    destination = "/tmp/vault.yaml"
  }
  provisioner "shell" {
    environment_vars = [
      "NICO_GIT_URL=${local.nico_git_url}",
      "NICO_GIT_REVISION=${local.nico_git_revision}",
      "HELM_VERSION=${local.helm_version}",
      "HELM_SHA256=${local.helm_sha256}",
      "HELMFILE_VERSION=${local.helmfile_version}",
      "HELMFILE_SHA256=${local.helmfile_sha256}",
      "K3S_VERSION=${local.k3s_version}",
      "K3S_SHA256=${local.k3s_sha256}"
    ]
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y ca-certificates curl git jq openssh-client python3 socat",
      "curl -fsSL https://get.helm.sh/helm-$HELM_VERSION-linux-amd64.tar.gz -o /tmp/helm.tar.gz",
      "echo \"$HELM_SHA256  /tmp/helm.tar.gz\" | sha256sum -c -",
      "tar -xzf /tmp/helm.tar.gz -C /tmp",
      "sudo install -m 0755 /tmp/linux-amd64/helm /usr/local/bin/helm",
      "curl -fsSL https://github.com/helmfile/helmfile/releases/download/$HELMFILE_VERSION/helmfile_$${HELMFILE_VERSION#v}_linux_amd64.tar.gz -o /tmp/helmfile.tar.gz",
      "echo \"$HELMFILE_SHA256  /tmp/helmfile.tar.gz\" | sha256sum -c -",
      "tar -xzf /tmp/helmfile.tar.gz -C /tmp helmfile",
      "sudo install -m 0755 /tmp/helmfile /usr/local/bin/helmfile",
      "curl -fsSL https://github.com/k3s-io/k3s/releases/download/v1.36.3%2Bk3s1/k3s -o /tmp/k3s",
      "echo \"$K3S_SHA256  /tmp/k3s\" | sha256sum -c -",
      "sudo install -m 0755 /tmp/k3s /usr/local/bin/kubectl",
      "sudo install -d -m 0755 /opt/nico/src /opt/nico/bin /opt/nico/lab-values /usr/local/libexec",
      "sudo git -C /opt/nico/src init",
      "sudo git -C /opt/nico/src remote add origin $NICO_GIT_URL",
      "sudo git -C /opt/nico/src fetch --depth 1 origin $NICO_GIT_REVISION",
      "sudo git -C /opt/nico/src checkout --detach FETCH_HEAD",
      "test \"$(sudo git -C /opt/nico/src rev-parse HEAD)\" = \"$NICO_GIT_REVISION\"",
      "sudo rm -rf /opt/nico/src/.git",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0755 /tmp/nico-tower-deploy /opt/nico/bin/deploy",
      "sudo install -m 0755 /tmp/nico-vpc /opt/nico/bin/nico-vpc",
      "sudo install -m 0755 /tmp/nico-agent-enroll /opt/nico/bin/nico-agent-enroll",
      "sudo install -m 0755 /tmp/nico-tower-status /usr/local/libexec/nico-tower-status",
      "sudo install -m 0644 /tmp/nico-tower-status.service /etc/systemd/system/nico-tower-status.service",
      "sudo install -m 0644 /tmp/nico-tower-vsock.service /etc/systemd/system/nico-tower-vsock.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo install -m 0644 /tmp/metallb.yaml /opt/nico/lab-values/metallb.yaml",
      "sudo install -m 0644 /tmp/nico-core.yaml /opt/nico/lab-values/nico-core.yaml",
      "sudo install -m 0644 /tmp/vault.yaml /opt/nico/lab-values/vault.yaml",
      "sudo install -m 0600 /tmp/90-vm.yaml /etc/netplan/90-vm.yaml",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo systemctl enable nico-tower-status.service nico-tower-vsock.service vm-vsock-ssh.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/tower/tower.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "2"
      "vm.memory_mib" = "4096"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({
        version = 1,
        readiness = { provider = "ssh", user = "vm", attempts = 60, interval = "2s", timeout = "3s" },
        health = { provider = "http", transport = "vsock", port = 8080, path = "/healthz" }
      })
    }
  }
}
