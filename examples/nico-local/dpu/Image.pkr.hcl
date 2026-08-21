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

variable "nico_hardware_shim_binary" {
  type    = string
  default = "../../../../nico-hardware-shim/build/linux-arm64/nico-hardware-shim"
}

variable "nico_hardware_shim_service" {
  type    = string
  default = "../../../../nico-hardware-shim/packaging/systemd/nico-hardware-shim.service"
}

variable "nico_dpu_bootstrap_binary" {
  type    = string
  default = "../../../../nico-hardware-shim/build/linux-arm64/nico-dpu-bootstrap"
}

variable "nico_dpu_bootstrap_service" {
  type    = string
  default = "../../../../nico-hardware-shim/packaging/systemd/nico-dpu-bootstrap.service"
}

variable "nico_flint_binary" {
  type    = string
  default = "../../../../nico-hardware-shim/build/linux-arm64/nico-flint"
}

variable "nico_scout_binary" {
  type    = string
  default = "../../../../infra-controller-dante-lab/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout"
}

source "qemu" "dpu" {
  iso_url              = "https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-arm64.img"
  iso_checksum         = "sha256:3e113fdd41f39e13729375173bb2ae793f87dc6db4294e5251ff2476971788ba"
  disk_image           = true
  qemu_binary          = "qemu-system-aarch64"
  accelerator          = "tcg"
  machine_type         = "virt"
  cpu_model            = "max"
  efi_firmware_code    = "/usr/share/AAVMF/AAVMF_CODE.fd"
  efi_firmware_vars    = "/usr/share/AAVMF/AAVMF_VARS.fd"
  efi_drop_efivars     = true
  qemuargs             = [["-serial", "file:output/dpu/serial.log"]]
  headless             = true
  format               = "qcow2"
  disk_size            = "8G"
  output_directory     = "output/dpu"
  vm_name              = "dpu.qcow2"
  memory               = 4096
  cpus                 = 4
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "30m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-dpu\nlocal-hostname: dpu\n"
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
  sources = ["source.qemu.dpu"]

  provisioner "file" {
    destination = "/tmp/vm-first-boot"
    content     = <<-SCRIPT
      #!/bin/sh
      set -eu
      trap 'printf "%s\\n" "VM-BEHAVIORAL-DPU/1 ERROR" >/dev/ttyS0' EXIT
      . /etc/vm/environment

      : "$${DPU_HOST_MAC:?DPU_HOST_MAC is required}"
      : "$${DPU_FABRIC_MAC:?DPU_FABRIC_MAC is required}"
      DPU_BRIDGE=$${DPU_BRIDGE:-br-fabric}
      DPU_MTU=$${DPU_MTU:-1500}
      DPU_CONTROL_MODE=$${DPU_CONTROL_MODE:-standalone}

      case "$DPU_BRIDGE" in
        *[!A-Za-z0-9_.-]*|'') echo "invalid DPU_BRIDGE" >&2; exit 1 ;;
      esac
      case "$DPU_MTU" in
        *[!0-9]*|'') echo "invalid DPU_MTU" >&2; exit 1 ;;
      esac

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
          echo "interface with MAC $1 was not found" >&2
          exit 1
        }
        target=$2
        [ "$current" = "$target" ] && return 0
        ip link set dev "$current" down
        ip link set dev "$current" name "$target"
      }

      rename_interface "$DPU_HOST_MAC" host0
      rename_interface "$DPU_FABRIC_MAC" fabric0

      systemctl start openvswitch-switch
      ip link set dev host0 up
      ip link set dev fabric0 up

      case "$DPU_CONTROL_MODE" in
        standalone)
          ovs-vsctl --may-exist add-br "$DPU_BRIDGE"
          ovs-vsctl set bridge "$DPU_BRIDGE" fail_mode=standalone stp_enable=false
          ovs-vsctl --may-exist add-port "$DPU_BRIDGE" host0
          ovs-vsctl --may-exist add-port "$DPU_BRIDGE" fabric0
          ovs-vsctl set interface host0 mtu_request="$DPU_MTU"
          ovs-vsctl set interface fabric0 mtu_request="$DPU_MTU"
          ip link set dev "$DPU_BRIDGE" up
          ;;
        nico-dpu-agent)
          : "$${DPU_FABRIC_ADDRESS:?DPU_FABRIC_ADDRESS is required in agent mode}"
          : "$${DPU_FABRIC_PEER_IPS:?DPU_FABRIC_PEER_IPS is required in agent mode}"
          : "$${DPU_ADMIN_MAC:?DPU_ADMIN_MAC is required in agent mode}"
          : "$${DPU_FACTORY_MAC:?DPU_FACTORY_MAC is required in agent mode}"
          : "$${NICO_CORE_API:?NICO_CORE_API is required in agent mode}"
          : "$${NICO_PXE_URL:?NICO_PXE_URL is required in agent mode}"
          : "$${NICO_DNS_ADDRESSES:?NICO_DNS_ADDRESSES is required in agent mode}"
          : "$${NICO_DPU_AGENT_IMAGE:?NICO_DPU_AGENT_IMAGE is required in agent mode}"
          : "$${NICO_DHCP_SERVER_IMAGE:?NICO_DHCP_SERVER_IMAGE is required in agent mode}"
          : "$${NVUE_USERNAME:?NVUE_USERNAME is required in agent mode}"
          : "$${NVUE_PASSWORD:?NVUE_PASSWORD is required in agent mode}"
          agent_registry=$${NICO_DPU_AGENT_IMAGE%%/*}
          case "$agent_registry" in
            *.*|*:*|localhost)
              printf '%s\n' '[[registry]]' "location = \"$agent_registry\"" 'insecure = true' \
                >/etc/containers/registries.conf.d/vm-nico-agent.conf
              ;;
          esac
          DPU_ADMIN_CIDR=$${DPU_ADMIN_CIDR:-10.124.0.0/24}
          DPU_ADMIN_GATEWAY=$${DPU_ADMIN_GATEWAY:-10.124.0.1}
          rename_interface "$DPU_ADMIN_MAC" admin0
          ip link set dev admin0 up
          fabric_address=$DPU_FABRIC_ADDRESS
          case "$fabric_address" in
            */*) ;;
            *) echo "DPU_FABRIC_ADDRESS must include a prefix length" >&2; exit 1 ;;
          esac
          ip address flush dev fabric0
          ip address add "$fabric_address" dev fabric0
          cat >/etc/systemd/network/00-vm-nico-admin.link <<EOF
      [Match]
      MACAddress=$DPU_ADMIN_MAC

      [Link]
      Name=admin0
      EOF
          cat >/etc/systemd/network/00-vm-nico-fabric.link <<EOF
      [Match]
      MACAddress=$DPU_FABRIC_MAC

      [Link]
      Name=fabric0
      EOF
          cat >/etc/systemd/network/00-vm-nico-host.link <<EOF
      [Match]
      MACAddress=$DPU_HOST_MAC

      [Link]
      Name=host0
      EOF
          cat >/etc/systemd/network/00-vm-nico-fabric.network <<EOF
      [Match]
      Name=fabric0

      [Network]
      Address=$fabric_address
      Gateway=10.120.0.1
      EOF
          cat >/etc/systemd/network/01-vm-nico-admin.network <<'EOF'
      [Match]
      Name=admin0

      [Network]
      DHCP=ipv4

      [DHCPv4]
      ClientIdentifier=mac
      UseRoutes=no
      EOF
          systemctl restart systemd-networkd
          grep -q '[[:space:]]carbide-api\.forge\([[:space:]]\|$\)' /etc/hosts ||
            printf '%s\n' '10.120.0.176 carbide-api.forge nico-api.lab.nico' >>/etc/hosts
          grep -q '[[:space:]]carbide-pxe\.forge\([[:space:]]\|$\)' /etc/hosts ||
            printf '%s\n' '192.168.49.202 carbide-pxe.forge carbide-pxe' >>/etc/hosts
          if ! grep -q '[[:space:]]carbide-ntp\.forge\([[:space:]]\|$\)' /etc/hosts; then
            for ntp_address in $(printf '%s' "$${NICO_NTP_DNS_ADDRESSES:-}" | tr ',' ' '); do
              printf '%s %s\n' "$ntp_address" carbide-ntp.forge >>/etc/hosts
            done
          fi
          ovs-vsctl --if-exists del-br "$DPU_BRIDGE"
          ovs-vsctl --if-exists del-br br-vpc
          export DPU_FABRIC_IP=$${fabric_address%/*}
          printf 'DPU_FABRIC_IP=%s\nDPU_ADMIN_CIDR=%s\nDPU_ADMIN_GATEWAY=%s\n' \
            "$DPU_FABRIC_IP" "$DPU_ADMIN_CIDR" "$DPU_ADMIN_GATEWAY" >>/etc/vm/environment
          systemctl enable --now nico-hardware-shim.service nico-dpu-bootstrap.service vm-nico-scout.service vm-nico-dhcp-server.service vm-nico-dpu-agent.service
          ;;
        *)
          echo "unsupported DPU_CONTROL_MODE: $DPU_CONTROL_MODE" >&2
          exit 1
          ;;
      esac

      : > /run/vm-behavioral-dpu-ready
      printf "%s\\n" "VM-BEHAVIORAL-DPU/1 READY" >/dev/ttyS0
      trap - EXIT
    SCRIPT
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

  provisioner "file" {
    source      = var.nico_hardware_shim_binary
    destination = "/tmp/nico-hardware-shim"
  }

  provisioner "file" {
    source      = var.nico_hardware_shim_service
    destination = "/tmp/nico-hardware-shim.service"
  }

  provisioner "file" {
    source      = var.nico_dpu_bootstrap_binary
    destination = "/tmp/nico-dpu-bootstrap"
  }

  provisioner "file" {
    source      = var.nico_dpu_bootstrap_service
    destination = "/tmp/nico-dpu-bootstrap.service"
  }

  provisioner "file" {
    source      = var.nico_flint_binary
    destination = "/tmp/nico-flint"
  }

  provisioner "file" {
    source      = var.nico_scout_binary
    destination = "/tmp/forge-scout"
  }

  provisioner "file" {
    source      = "vm-nico-scout.service"
    destination = "/tmp/vm-nico-scout.service"
  }

  provisioner "file" {
    source      = "vm-nico-dpu-agent.service"
    destination = "/tmp/vm-nico-dpu-agent.service"
  }

  provisioner "file" {
    source      = "vm-nico-dhcp-server.service"
    destination = "/tmp/vm-nico-dhcp-server.service"
  }

  provisioner "file" {
    source      = "vm-nico-agent-filesystem.conf"
    destination = "/tmp/vm-nico-agent-filesystem.conf"
  }

  provisioner "shell" {
    inline = [
      "sudo cloud-init status --wait",
      "sudo apt-get update",
      "sudo env DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1 apt-get install -y curl libtss2-esys-3.0.2-0t64 libtss2-tctildr0t64 openvswitch-switch openssl podman socat",
      "echo 'network: {config: disabled}' | sudo tee /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg >/dev/null",
      "sudo rm -f /etc/netplan/50-cloud-init.yaml",
      "sudo systemctl mask systemd-networkd-wait-online.service",
      "sudo install -d -m 0755 /usr/local/libexec",
      "sudo install -m 0755 /tmp/vm-first-boot /usr/local/libexec/vm-first-boot",
      "sudo install -m 0755 /tmp/nico-hardware-shim /usr/local/bin/nico-hardware-shim",
      "sudo install -m 0755 /tmp/nico-dpu-bootstrap /usr/local/bin/nico-dpu-bootstrap",
      "sudo install -m 0755 /tmp/nico-flint /usr/local/bin/flint",
      "sudo install -m 0755 /tmp/forge-scout /usr/local/bin/forge-scout",
      "sudo install -m 0644 /tmp/vm-vsock-ssh.service /etc/systemd/system/vm-vsock-ssh.service",
      "sudo install -m 0644 /tmp/nico-hardware-shim.service /etc/systemd/system/nico-hardware-shim.service",
      "sudo install -m 0644 /tmp/nico-dpu-bootstrap.service /etc/systemd/system/nico-dpu-bootstrap.service",
      "sudo install -m 0644 /tmp/vm-nico-scout.service /etc/systemd/system/vm-nico-scout.service",
      "sudo install -m 0644 /tmp/vm-nico-dpu-agent.service /etc/systemd/system/vm-nico-dpu-agent.service",
      "sudo install -m 0644 /tmp/vm-nico-dhcp-server.service /etc/systemd/system/vm-nico-dhcp-server.service",
      "sudo install -m 0644 /tmp/vm-nico-agent-filesystem.conf /usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf",
      "sudo systemd-tmpfiles --create /usr/lib/tmpfiles.d/vm-nico-agent-filesystem.conf",
      "sudo install -d -m 0700 /opt/forge",
      "sudo install -d -m 0700 /etc/nico-hardware-shim",
      "sudo openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj /CN=nico-hardware-shim -keyout /etc/nico-hardware-shim/tls.key -out /etc/nico-hardware-shim/tls.crt",
      "sudo chmod 0600 /etc/nico-hardware-shim/tls.key",
      "sudo install -d -m 0755 /etc/containers/registries.conf.d",
      "printf '%s\n' '[[registry]]' 'location = \"10.120.0.1:5000\"' 'insecure = true' | sudo tee /etc/containers/registries.conf.d/nico-lab.conf >/dev/null",
      "sudo systemctl enable vm-vsock-ssh.service",
      "sudo cloud-init clean --logs",
      "sudo rm -f /var/lib/dbus/machine-id",
      "sudo truncate -s 0 /etc/machine-id"
    ]
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/dpu/dpu.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "aarch64"
      "vm.cpus"       = "4"
      "vm.memory_mib" = "4096"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["test", "-f", "/run/vm-behavioral-dpu-ready"], attempts = 100, interval = "2s", timeout = "3s" } })
    }
  }
}
