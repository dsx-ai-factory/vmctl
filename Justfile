# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set shell := ["bash", "-euo", "pipefail", "-c"]

go_version := "1.26.7"
gosec_version := "v2.28.0"
staticcheck_version := "v0.8.0-rc.1"
go_os := "linux"
go_arch := "amd64"
go_archive := "go" + go_version + "." + go_os + "-" + go_arch + ".tar.gz"

default:
    @just --list

# Compile every Go package and write local executables to build/bin.
build: _require-go
    mkdir -p build/bin
    go build -o build/bin/ ./...

# Install vm into Go's binary directory for development.
install: install-tools

# Install a versioned Go toolchain under the current user's ~/.local directory.
install-golang:
    #!/usr/bin/env bash
    set -euo pipefail

    archive="{{ go_archive }}"
    download_url="https://go.dev/dl/${archive}"
    install_parent="${HOME:?HOME is not set}/.local"
    install_dir="${install_parent}/go"

    command -v curl >/dev/null || { echo "curl is required to install Go." >&2; exit 1; }
    command -v tar >/dev/null || { echo "tar is required to install Go." >&2; exit 1; }

    mkdir -p -- "$install_parent"
    staging_dir="$(mktemp -d "${install_parent}/.go-install.XXXXXX")"
    backup_dir="${staging_dir}/previous-go"
    installed=0
    cleanup() {
        status=$?
        trap - EXIT
        if [[ "$installed" -eq 0 && ( -e "$backup_dir" || -L "$backup_dir" ) && ! -e "$install_dir" && ! -L "$install_dir" ]]; then
            if ! mv -- "$backup_dir" "$install_dir"; then
                echo "Go installation failed and the previous installation could not be restored." >&2
                echo "Previous installation: $backup_dir" >&2
                exit 1
            fi
        fi
        rm -rf -- "$staging_dir"
        exit "$status"
    }
    trap cleanup EXIT

    echo "Downloading Go {{ go_version }} for {{ go_os }}/{{ go_arch }}..."
    curl --fail --location --show-error --silent --retry 3 \
        --output "${staging_dir}/${archive}" "$download_url"
    tar -C "$staging_dir" -xzf "${staging_dir}/${archive}"
    if [[ ! -x "${staging_dir}/go/bin/go" ]]; then
        echo "Downloaded archive does not contain an executable Go toolchain." >&2
        exit 1
    fi

    if [[ -e "$install_dir" || -L "$install_dir" ]]; then
        mv -- "$install_dir" "$backup_dir"
    fi
    mv -- "${staging_dir}/go" "$install_dir"
    installed=1

    echo "Installed Go {{ go_version }} in $install_dir."
    echo "Add Go to PATH by placing this line in your shell startup file:"
    echo
    echo '  export PATH="$HOME/.local/go/bin:$PATH"'

# Run the normal internal Go test suite. Live external integrations remain opt-in.
test: _require-go
    go test ./...

# Preserve the former granular name as a compatibility alias.
test-unit: test

# Run the host-safe integration suite with recovery instrumentation enabled.
test-integration: _require-go
    go test -tags recoverytest ./...

# Preserve the recovery-specific name as a compatibility alias.
test-recovery: test-integration

# Run the host-safe Go suite with the race detector.
test-race: _require-go
    go test -race ./...

# Prove that a real Docker registry accepts a .vmi artifact as a container layer.
test-oci-registry: _require-go _require-docker
    VM_OCI_REGISTRY_INTEGRATION=1 go test ./internal/imageartifact -run TestOCIRegistryAcceptsVMIAsContainerLayer -v

# Run Go's static analysis.
vet: _require-go
    go vet ./...

# Install the pinned third-party static analysis tools under build/tools.
install-check-tools: _require-go
    mkdir -p "{{ justfile_directory() }}/build/tools"
    GOBIN="{{ justfile_directory() }}/build/tools" GOTOOLCHAIN=go{{ go_version }} \
        go install github.com/securego/gosec/v2/cmd/gosec@{{ gosec_version }}
    touch "{{ justfile_directory() }}/build/tools/.gosec-{{ gosec_version }}"
    GOBIN="{{ justfile_directory() }}/build/tools" GOTOOLCHAIN=go{{ go_version }} \
        go install honnef.co/go/tools/cmd/staticcheck@{{ staticcheck_version }}
    touch "{{ justfile_directory() }}/build/tools/.staticcheck-{{ staticcheck_version }}"

# Scan Go code for security problems. Suppressions must be narrow and justified.
gosec: _require-go _require-gosec
    "{{ justfile_directory() }}/build/tools/gosec" \
        -quiet -nosec-require-rules -nosec-require-justification ./...

# Run the full configured Staticcheck suite.
staticcheck: _require-go _require-staticcheck
    "{{ justfile_directory() }}/build/tools/staticcheck" ./...

# Verify that repository identity, development version, toolchain, formats, and
# boundary documentation remain synchronized.
check-consistency:
    "{{ justfile_directory() }}/scripts/check-source-consistency.sh"

# Run the pull-request gate locally.
check-ci: _require-go _require-gosec _require-staticcheck
    "{{ justfile_directory() }}/scripts/check-source-consistency.sh"
    "{{ justfile_directory() }}/scripts/check-license-headers.sh"
    "{{ justfile_directory() }}/scripts/check-release-publish.sh"
    "{{ justfile_directory() }}/scripts/check-l1-workflow.sh"
    "{{ justfile_directory() }}/scripts/check-nico-local-dpu-enrollment.sh"
    go test ./...
    go test -tags recoverytest ./...
    go test -race ./...
    "{{ justfile_directory() }}/build/tools/gosec" \
        -quiet -nosec-require-rules -nosec-require-justification ./...
    go vet ./...
    go vet -tags recoverytest ./...
    "{{ justfile_directory() }}/build/tools/staticcheck" ./...
    mkdir -p build/bin
    go build -o build/bin/ ./...

# Verify Apache-2.0 SPDX headers on first-party source and documentation.
check-license:
    "{{ justfile_directory() }}/scripts/check-license-headers.sh"

# Validate the nested-L1 harness without booting an L1 VM.
check-l1:
    just --justfile "{{ justfile_directory() }}/integration/Justfile" check

# Pull the configured L1 bases and run the complete nested acceptance matrix.
test-full:
    just --justfile "{{ justfile_directory() }}/integration/Justfile" run

# Pull and exercise every published reusable library image inside Ubuntu 26.04.
test-library-full:
    VM_INTEGRATION_BASES="${VM_INTEGRATION_BASES:-ubuntu-26.04}" \
        VM_INTEGRATION_TESTS=library-images \
        just --justfile "{{ justfile_directory() }}/integration/Justfile" run

# Preserve the topology-specific name as a compatibility alias.
test-l1: test-full

# Build deterministic Linux release archives from explicit source metadata.
release-build version revision build_time source_date_epoch:
    VERSION="{{ version }}" REVISION="{{ revision }}" BUILD_TIME="{{ build_time }}" \
        SOURCE_DATE_EPOCH="{{ source_date_epoch }}" DIRTY=false \
        "{{ justfile_directory() }}/scripts/build-release.sh"

# Verify release contents, checksums, executable modes, architectures, and provenance.
release-check version revision:
    VERSION="{{ version }}" REVISION="{{ revision }}" \
        "{{ justfile_directory() }}/scripts/check-release.sh"

# Install host dependencies and the root-owned production vm binary through vm.
install-host: build
    sudo build/bin/vm host deps --install --build-tools
    sudo build/bin/vm host setup --apply --skip-deps --user-id "$(id -u)"
    @echo "Host installation complete. Run 'vm doctor' to verify device access."

# Install QEMU, PXE ROMs, and host networking tools.
install-runtime: _require-apt
    sudo apt-get update
    sudo apt-get install -y qemu-system-x86 qemu-utils ipxe-qemu iproute2 openssh-client sudo acl util-linux wireguard-tools apparmor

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

# Run the local unit and static checks without installing host packages.
check: check-consistency test gosec vet staticcheck

_require-apt:
    @command -v apt-get >/dev/null || { echo "These recipes currently support Debian and Ubuntu hosts with apt-get." >&2; exit 1; }
    @command -v sudo >/dev/null || { echo "sudo is required to install host packages." >&2; exit 1; }

_require-go:
    @command -v go >/dev/null || { echo "Go {{ go_version }} or newer is required to build vm." >&2; exit 1; }
    @required="{{ go_version }}"; installed="$(go env GOVERSION | sed 's/^go//')"; test "$(printf '%s\n%s\n' "$required" "$installed" | sort -V | head -n1)" = "$required" || { echo "Go $required or newer is required; found $installed." >&2; exit 1; }

_require-gosec:
    @test -x "{{ justfile_directory() }}/build/tools/gosec" && test -f "{{ justfile_directory() }}/build/tools/.gosec-{{ gosec_version }}" || { echo "gosec {{ gosec_version }} is required; run 'just install-check-tools'." >&2; exit 1; }

_require-staticcheck:
    @test -x "{{ justfile_directory() }}/build/tools/staticcheck" && test -f "{{ justfile_directory() }}/build/tools/.staticcheck-{{ staticcheck_version }}" || { echo "Staticcheck {{ staticcheck_version }} is required; run 'just install-check-tools'." >&2; exit 1; }

_require-docker:
    @command -v docker >/dev/null || { echo "Docker is required for the OCI registry compatibility test." >&2; exit 1; }
    @docker info >/dev/null || { echo "A running Docker daemon is required for the OCI registry compatibility test." >&2; exit 1; }
