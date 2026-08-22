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

source "qemu" "integration_host" {
  iso_url              = "https://download.rockylinux.org/pub/rocky/10.2/images/x86_64/Rocky-10-GenericCloud-Base-10.2-20260525.0.x86_64.qcow2"
  iso_checksum         = "sha256:9fc9e9ff16888bb68ac39b0392e25c9c92684d50c85f1cce6ab549363bbc4b48"
  disk_image           = true
  accelerator          = "kvm"
  cpu_model            = "host"
  headless             = true
  format               = "qcow2"
  disk_size            = "100G"
  output_directory     = "output/integration-host"
  vm_name              = "rocky-10.2.qcow2"
  memory               = 4096
  cpus                 = 4
  ssh_username         = "vm"
  ssh_private_key_file = var.vm_ssh_private_key_file
  ssh_timeout          = "15m"
  shutdown_command     = "sudo shutdown -P now"
  cd_label             = "cidata"
  cd_content = {
    "meta-data" = "instance-id: vm-integration-rocky-10.2\nlocal-hostname: vm-integration-rocky-10.2\n"
    "user-data" = <<-CLOUD
      #cloud-config
      users:
        - name: vm
          groups: [wheel]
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
  sources = ["source.qemu.integration_host"]

  provisioner "file" {
    source      = "first-boot.sh"
    destination = "/tmp/vm-integration-first-boot"
  }

  provisioner "file" {
    destination = "/tmp/vm-vsock-ssh.service"
    content     = <<-UNIT
      [Unit]
      Description=Bridge VM vsock to local SSH
      After=sshd.service
      Requires=sshd.service

      [Service]
      ExecStart=/usr/bin/socat VSOCK-LISTEN:22,reuseaddr,fork TCP4:127.0.0.1:22
      Restart=always

      [Install]
      WantedBy=multi-user.target
    UNIT
  }

  provisioner "shell" {
    execute_command = "chmod +x '{{ .Path }}'; sudo -E '{{ .Path }}'"
    script          = "provision.sh"
  }

  post-processor "manifest" {
    output = "packer-manifest.json"
    custom_data = {
      "vm.disk_path"  = "output/integration-host/rocky-10.2.qcow2"
      "vm.format"     = "qcow2"
      "vm.arch"       = "x86_64"
      "vm.cpus"       = "24"
      "vm.memory_mib" = "32768"
      "vm.ssh_user"   = "vm"
      "vm.probes"     = jsonencode({ version = 1, readiness = { provider = "ssh", user = "vm", command = ["test", "-f", "/run/vm-integration-ready"], attempts = 100, interval = "3s", timeout = "3s" } })
    }
  }
}
