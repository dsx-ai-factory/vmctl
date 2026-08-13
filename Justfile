set shell := ["bash", "-euo", "pipefail", "-c"]

default:
    @just --list

# Compile every Go package.
build: _require-go
    go build ./...

# Install vm and vm-netd into Go's binary directory.
install: install-tools

# Run all Go tests.
test: _require-go
    go test ./...

# Run Go's static analysis.
vet: _require-go
    go vet ./...

# Install the x86 host dependencies and the vm binaries.
install-host: install-runtime install-packer install
    @echo "Host installation complete. Run 'vm doctor' to verify device access."

# Install QEMU, PXE ROMs, passt egress, and host networking tools.
install-runtime: _require-apt
    sudo apt-get update
    sudo apt-get install -y qemu-system-x86 qemu-utils ipxe-qemu passt iproute2 openssh-client sudo

# Install Packer from HashiCorp's apt repository and its ISO authoring dependency.
install-packer: _require-apt
    #!/usr/bin/env bash
    set -euo pipefail

    sudo apt-get update
    sudo apt-get install -y ca-certificates curl gpg xorriso

    key_file="$(mktemp)"
    trap 'rm -f "$key_file"' EXIT
    curl -fsSL https://apt.releases.hashicorp.com/gpg | gpg --dearmor --yes --output "$key_file"
    sudo install -m 0644 "$key_file" /usr/share/keyrings/hashicorp-archive-keyring.gpg

    . /etc/os-release
    codename="${UBUNTU_CODENAME:-${VERSION_CODENAME:-}}"
    if [[ -z "$codename" ]]; then
        echo "Could not determine the Debian or Ubuntu release codename." >&2
        exit 1
    fi

    architecture="$(dpkg --print-architecture)"
    repository="deb [arch=$architecture signed-by=/usr/share/keyrings/hashicorp-archive-keyring.gpg] https://apt.releases.hashicorp.com $codename main"
    printf '%s\n' "$repository" | sudo tee /etc/apt/sources.list.d/hashicorp.list >/dev/null

    sudo apt-get update
    sudo apt-get install -y packer

# Build and install vm and vm-netd into Go's binary directory.
install-tools: _require-go
    go install ./cmd/vm ./cmd/vm-netd
    @install_dir="$(go env GOBIN)"; if [[ -z "$install_dir" ]]; then install_dir="$(go env GOPATH)/bin"; fi; echo "Installed vm and vm-netd to $install_dir."

# Install optional QEMU and UEFI firmware support for aarch64 profiles.
install-aarch64: _require-apt
    sudo apt-get update
    sudo apt-get install -y qemu-system-arm qemu-efi-aarch64

# Run the local checks without installing host packages.
check: test vet

_require-apt:
    @command -v apt-get >/dev/null || { echo "These recipes currently support Debian and Ubuntu hosts with apt-get." >&2; exit 1; }
    @command -v sudo >/dev/null || { echo "sudo is required to install host packages." >&2; exit 1; }

_require-go:
    @command -v go >/dev/null || { echo "Go 1.25 or newer is required to build vm." >&2; exit 1; }
    @required=1.25; installed="$(go env GOVERSION | sed 's/^go//')"; test "$(printf '%s\n%s\n' "$required" "$installed" | sort -V | head -n1)" = "$required" || { echo "Go $required or newer is required; found $installed." >&2; exit 1; }
