set shell := ["bash", "-euo", "pipefail", "-c"]

default:
    @just --list

# Compile every Go package and write local executables to build/bin.
build: _require-go
    mkdir -p build/bin
    go build -o build/bin/ ./...

# Install vm into Go's binary directory for development.
install: install-tools

# Run all Go tests.
test: _require-go
    go test ./...

# Prove that a real Docker registry accepts a .vmi artifact as a container layer.
test-oci-registry: _require-go _require-docker
    VM_OCI_REGISTRY_INTEGRATION=1 go test ./internal/imageartifact -run TestOCIRegistryAcceptsVMIAsContainerLayer -v

# Run Go's static analysis.
vet: _require-go
    go vet ./...

# Install the x86 host dependencies and root-owned production vm binary.
install-host: install-runtime install-packer install-system
    @echo "Host installation complete. Run 'vm doctor' to verify device access."

# Install QEMU, PXE ROMs, and host networking tools.
install-runtime: _require-apt
    sudo apt-get update
    sudo apt-get install -y qemu-system-x86 qemu-utils ipxe-qemu iproute2 openssh-client sudo acl util-linux wireguard-tools apparmor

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

# Build and install vm into Go's binary directory.
install-tools: _require-go
    go install ./cmd/vm
    @install_dir="$(go env GOBIN)"; if [[ -z "$install_dir" ]]; then install_dir="$(go env GOPATH)/bin"; fi; echo "Installed vm to $install_dir."

# Build vm and authorize this checkout for rootless networking on Ubuntu.
setup-dev: build
    #!/usr/bin/env bash
    set -euo pipefail

    command -v sudo >/dev/null || { echo "sudo is required to install the development AppArmor profile." >&2; exit 1; }
    if [[ -r /etc/apparmor.d/abi/4.0 ]]; then
        command -v apparmor_parser >/dev/null || { echo "apparmor_parser is required to install the development AppArmor profile." >&2; exit 1; }

        repo_root="{{ justfile_directory() }}"
        dev_binary="$repo_root/build/bin/vm"
        template="$repo_root/packaging/apparmor/vm-dev.in"
        profile_file="$(mktemp)"
        trap 'rm -f "$profile_file"' EXIT

        [[ "$dev_binary" != *$'\n'* ]] || { echo "The repository path cannot contain a newline." >&2; exit 1; }
        escaped_binary="$(printf '%s' "$dev_binary" | sed -e 's/[\\&|\"]/\\&/g')"
        sed "s|@VM_DEV_BINARY@|$escaped_binary|g" "$template" >"$profile_file"

        apparmor_parser -Q -K "$profile_file"
        sudo install -o root -g root -m 0644 "$profile_file" /etc/apparmor.d/vm-dev
        sudo apparmor_parser -r /etc/apparmor.d/vm-dev
        echo "Authorized development vm binary: $dev_binary"
    else
        restriction=0
        restriction_path=/proc/sys/kernel/apparmor_restrict_unprivileged_userns
        if [[ -e "$restriction_path" ]]; then
            if [[ ! -r "$restriction_path" ]]; then
                echo "AppArmor user namespace restriction could not be inspected" >&2
                echo "  expected path: $restriction_path" >&2
                echo "  reason: not readable" >&2
                echo "  hint: inspect the path permissions, then retry development setup" >&2
                exit 1
            fi
            if ! IFS= read -r restriction <"$restriction_path"; then
                echo "AppArmor user namespace restriction could not be inspected" >&2
                echo "  expected path: $restriction_path" >&2
                echo "  reason: read failed" >&2
                echo "  hint: inspect the host AppArmor configuration, then retry development setup" >&2
                exit 1
            fi
        fi
        if [[ "$restriction" == 1 ]]; then
            echo "AppArmor user namespace policy is unavailable" >&2
            echo "  expected path: /etc/apparmor.d/abi/4.0" >&2
            echo "  user namespace restriction: enabled" >&2
            echo "  hint: reinstall the apparmor package, then retry development setup" >&2
            exit 1
        elif [[ "$restriction" != 0 ]]; then
            echo "AppArmor user namespace restriction is invalid" >&2
            echo "  expected path: $restriction_path" >&2
            echo "  expected value: 0 or 1" >&2
            echo "  observed value: $restriction" >&2
            echo "  hint: inspect the host AppArmor configuration, then retry development setup" >&2
            exit 1
        fi
        if [[ -e /etc/apparmor.d/vm-dev || -L /etc/apparmor.d/vm-dev ]]; then
            sudo rm -- /etc/apparmor.d/vm-dev
        fi
        echo "AppArmor ABI 4.0 is unavailable; no development user namespace profile is required."
    fi

# Install root-owned vm, its AppArmor userns policy, and device ACL policy.
install-system: _require-go _require-apt build
    #!/usr/bin/env bash
    set -euo pipefail

    sudo install -o root -g root -m 0755 build/bin/vm /usr/local/bin/vm

    if [[ -r /etc/apparmor.d/abi/4.0 ]]; then
        command -v apparmor_parser >/dev/null || { echo "apparmor_parser is required to install the AppArmor profile." >&2; exit 1; }
        apparmor_parser -Q -K packaging/apparmor/usr.local.bin.vm
        sudo install -o root -g root -m 0644 packaging/apparmor/usr.local.bin.vm /etc/apparmor.d/usr.local.bin.vm
        sudo apparmor_parser -r /etc/apparmor.d/usr.local.bin.vm
    else
        restriction=0
        restriction_path=/proc/sys/kernel/apparmor_restrict_unprivileged_userns
        if [[ -e "$restriction_path" ]]; then
            if [[ ! -r "$restriction_path" ]]; then
                echo "AppArmor user namespace restriction could not be inspected" >&2
                echo "  expected path: $restriction_path" >&2
                echo "  reason: not readable" >&2
                echo "  hint: inspect the path permissions, then retry host installation" >&2
                exit 1
            fi
            if ! IFS= read -r restriction <"$restriction_path"; then
                echo "AppArmor user namespace restriction could not be inspected" >&2
                echo "  expected path: $restriction_path" >&2
                echo "  reason: read failed" >&2
                echo "  hint: inspect the host AppArmor configuration, then retry host installation" >&2
                exit 1
            fi
        fi
        if [[ "$restriction" == 1 ]]; then
            echo "AppArmor user namespace policy is unavailable" >&2
            echo "  expected path: /etc/apparmor.d/abi/4.0" >&2
            echo "  user namespace restriction: enabled" >&2
            echo "  hint: reinstall the apparmor package, then retry host installation" >&2
            exit 1
        elif [[ "$restriction" != 0 ]]; then
            echo "AppArmor user namespace restriction is invalid" >&2
            echo "  expected path: $restriction_path" >&2
            echo "  expected value: 0 or 1" >&2
            echo "  observed value: $restriction" >&2
            echo "  hint: inspect the host AppArmor configuration, then retry host installation" >&2
            exit 1
        fi
        if [[ -e /etc/apparmor.d/usr.local.bin.vm || -L /etc/apparmor.d/usr.local.bin.vm ]]; then
            sudo rm -- /etc/apparmor.d/usr.local.bin.vm
        fi
        echo "AppArmor ABI 4.0 is unavailable; no user namespace profile is required."
    fi

    rule_file="$(mktemp)"
    trap 'rm -f "$rule_file"' EXIT
    sed "s/@VM_UID@/$(id -u)/g" packaging/udev/70-vm-uaccess.rules.in >"$rule_file"
    sudo install -o root -g root -m 0644 "$rule_file" "/etc/udev/rules.d/70-vm-uaccess-$(id -u).rules"
    sudo udevadm control --reload-rules
    if command -v modprobe >/dev/null; then
        sudo modprobe vhost_vsock
    fi
    for device in /dev/kvm /dev/vhost-vsock; do
        if [[ -e "$device" ]]; then
            device_path="$(udevadm info --query=path --name="$device" 2>/dev/null || true)"
            if [[ -n "$device_path" && -e "/sys$device_path" ]]; then
                sudo udevadm trigger --action=change --settle "/sys$device_path"
            fi
            sudo setfacl -m "u:$(id -u):rw" "$device"
        fi
    done

# Install optional QEMU and UEFI firmware support for aarch64 images.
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

_require-docker:
    @command -v docker >/dev/null || { echo "Docker is required for the OCI registry compatibility test." >&2; exit 1; }
    @docker info >/dev/null || { echo "A running Docker daemon is required for the OCI registry compatibility test." >&2; exit 1; }
