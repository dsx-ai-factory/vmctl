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

source "qemu" "gateway" {
  iso_url = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img"
  iso_checksum = "sha256:9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05"
  disk_image = true
  accelerator = "kvm"
  headless = true
  format = "qcow2"
  disk_size = "4G"
  output_directory = "output/gateway"
  vm_name = "gateway.qcow2"
  memory = 1024
  cpus = 1
  ssh_username = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout = "10m"
  shutdown_command = "sudo shutdown -P now"
  cd_label = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-nico-gateway\nlocal-hostname: nico-gateway\n"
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
  sources = ["source.qemu.gateway"]

  provisioner "file" {
    destination = "/tmp/vm-first-boot"
    content = <<-SCRIPT
      #!/bin/sh
      set -eu

      . /etc/vm/environment
      : "$${NICO_GATEWAY_SITE_MAC:?NICO_GATEWAY_SITE_MAC is required}"
      : "$${NICO_GATEWAY_OOB_MAC:?NICO_GATEWAY_OOB_MAC is required}"
      : "$${NICO_GATEWAY_ADMIN_MAC:?NICO_GATEWAY_ADMIN_MAC is required}"

      interface_for_mac() {
        wanted=$(printf '%s' "$1" | tr 'A-F' 'a-f')
        for address_file in /sys/class/net/*/address; do
          [ "$(cat "$address_file")" = "$wanted" ] || continue
          basename "$(dirname "$address_file")"
          return 0
        done
        return 1
      }

      rename_interface() {
        current=$(interface_for_mac "$1") || {
          echo "gateway interface with MAC $1 was not found" >&2
          exit 1
        }
        target=$2
        [ "$current" = "$target" ] && return 0
        ip link set dev "$current" down
        ip link set dev "$current" name "$target"
      }

      rename_interface "$NICO_GATEWAY_SITE_MAC" site0
      rename_interface "$NICO_GATEWAY_OOB_MAC" oob0
      rename_interface "$NICO_GATEWAY_ADMIN_MAC" admin0

      cat >/etc/netplan/90-vm.yaml <<'EOF'
      network:
        version: 2
        ethernets:
          site0:
            addresses: [10.120.0.1/24]
          oob0:
            addresses: [10.121.0.1/24]
          admin0:
            addresses: [10.124.0.1/24]
          ens3:
            dhcp4: true
      EOF
      rm -f /etc/netplan/50-cloud-init.yaml
      cat >/etc/dnsmasq.d/vm-nico.conf <<'EOF'
      interface=site0
      bind-dynamic
      dhcp-authoritative
      dhcp-range=10.120.0.100,10.120.0.149,255.255.255.0,12h
      dhcp-option=tag:site0,option:router,10.120.0.1
      dhcp-option=tag:site0,option:dns-server,10.120.0.1
      no-resolv
      server=10.0.2.3
      EOF
      cat >/etc/nftables.conf <<'EOF'
      table inet vm_nico_gateway {
        chain forward { type filter hook forward priority filter; policy accept; }
        chain postrouting {
          type nat hook postrouting priority srcnat; policy accept;
          oifname "ens3" masquerade
        }
      }
      EOF
      netplan apply
      systemctl restart nftables dnsmasq
      systemctl enable --now vm-nico-registry-proxy.service vm-nico-api-proxy.service vm-nico-dhcp-relay.service
      touch /run/vm-nico-gateway-ready
    SCRIPT
  }
  provisioner "file" {
    destination = "/tmp/vm-nico-dhcp-relay.service"
    content = <<-UNIT
      [Unit]
      Description=Relay OOB and admin DHCP to NICo
      After=network-online.target
      [Service]
      ExecStart=/usr/sbin/dhcrelay -d -4 -i oob0 -i admin0 10.121.0.160
      Restart=always
      RestartSec=2
      [Install]
      WantedBy=multi-user.target
    UNIT
  }

  provisioner "file" {
    destination = "/tmp/vm-nico-registry-proxy.service"
    content = <<-UNIT
      [Unit]
      Description=Proxy lab registry to host loopback registry
      After=network-online.target
      [Service]
      ExecStart=/usr/bin/socat TCP-LISTEN:5000,bind=10.120.0.1,reuseaddr,fork TCP:10.0.2.2:5000
      Restart=always
      [Install]
      WantedBy=multi-user.target
    UNIT
  }
  provisioner "file" {
    destination = "/tmp/vm-nico-api-proxy.service"
    content = <<-UNIT
      [Unit]
      Description=Proxy host-published NICo API
      After=network-online.target
      [Service]
      ExecStart=/usr/bin/socat TCP-LISTEN:8443,reuseaddr,fork TCP:10.120.0.176:443
      Restart=always
      RestartSec=2
      [Install]
      WantedBy=multi-user.target
    UNIT
  }
  provisioner "file" {
    destination = "/tmp/vm-vsock-ssh.service"
    content = <<-UNIT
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
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y dnsmasq isc-dhcp-relay nftables socat",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/90-vm-nico-gateway.conf >/dev/null",
      "sudo install -d -m 0755 /usr/local/libexec",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0644 /tmp/vm-nico-registry-proxy.service /etc/systemd/system/vm-nico-registry-proxy.service",
      "sudo install -m 0644 /tmp/vm-nico-api-proxy.service /etc/systemd/system/vm-nico-api-proxy.service",
      "sudo install -m 0644 /tmp/vm-nico-dhcp-relay.service /etc/systemd/system/vm-nico-dhcp-relay.service",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo systemctl enable dnsmasq nftables vm-vsock-ssh.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }
  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path" = "output/gateway/gateway.qcow2"
      "vm.format" = "qcow2"
      "vm.arch" = "x86_64"
      "vm.cpus" = "1"
      "vm.memory_mib" = "1024"
      "vm.ssh_user" = "vm"
      "vm.probes" = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["test", "-f", "/run/vm-nico-gateway-ready"], attempts = 100, interval = "2s", timeout = "3s" } })
    }
  }
}
