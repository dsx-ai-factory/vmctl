# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set shell := ["bash", "-euo", "pipefail", "-c"]

go_version := "1.26.7"
actionlint_version := "v1.7.12"
gosec_version := "v2.28.0"
staticcheck_version := "v0.8.0-rc.1"
go_os := "linux"
go_arch := "amd64"
go_archive := "go" + go_version + "." + go_os + "-" + go_arch + ".tar.gz"

import 'examples/.Just'
import 'integration/.Just'
import 'library/.Just'

# List the available repository operations.
[group("general")]
default:
    @just --list

# Prune unused image versions from example, integration, and library state.
[group("cleanup")]
prune-all: prune-examples prune-integration prune-library

# Compile every Go package and write local executables to build/bin.
[group("build")]
build: _require-go
    mkdir -p build/bin
    go build -o build/bin/ ./...
    go -C tools/builder build -o ../../build/bin/library-builder .

# Format every Go source file in the repository.
[group("format")]
fmt: _require-go
    find "{{ justfile_directory() }}" \
        \( -path "{{ justfile_directory() }}/.git" \
            -o -path "{{ justfile_directory() }}/.state" \
            -o -path "{{ justfile_directory() }}/build" \
            -o -path "{{ justfile_directory() }}/integration/.work" \) -prune \
        -o -type f -name '*.go' -print0 \
        | xargs -0 gofmt -w

# Build, publish, or build and publish one reusable-library image.
[group("build")]
library-build image action="build-push":
    just --justfile "{{ justfile_directory() }}/integration/Justfile" library-build "{{ image }}" "{{ action }}"

# List reusable-library images from the validated build graph.
[group("build")]
library-list: build
    @"{{ justfile_directory() }}/build/bin/library-builder" \
        --library-dir "{{ justfile_directory() }}/library" names

# Build one catalog image into the repository-local image state.
[group("build")]
library-local-build image: build
    bash "{{ justfile_directory() }}/scripts/build-local-library.sh" \
        "{{ justfile_directory() }}/build/bin/vm" \
        "{{ justfile_directory() }}/.state" \
        "{{ image }}"

# Install vm into Go's binary directory for development.
[group("install")]
install: _require-go
    go install ./cmd/vm
    @install_dir="$(go env GOBIN)"; if [[ -z "$install_dir" ]]; then install_dir="$(go env GOPATH)/bin"; fi; echo "Installed vm to $install_dir."

# Install a versioned Go toolchain under the current user's ~/.local directory.
[group("install")]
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

# Run the short Go suite in the normal production build.
[group("test")]
test-short: _require-go
    go test ./...
    go -C tools/builder test ./...

# Run every host-safe Go test, including the recovery-instrumented build.
[group("test")]
test: test-short _require-go
    go test -tags recoverytest ./...

# List the available direct-host functional acceptance test keys.
[group("test")]
test-acceptance-list:
    @just --justfile "{{ justfile_directory() }}/integration/Justfile" list-tests

# Run one complex acceptance test, or all default tests, directly on this host.
[group("test")]
test-acceptance key:
    @if [[ "{{ key }}" == all ]]; then \
        just --justfile "{{ justfile_directory() }}/integration/Justfile" acceptance; \
    else \
        VM_INTEGRATION_TESTS="{{ key }}" just --justfile "{{ justfile_directory() }}/integration/Justfile" acceptance; \
    fi

# List the available L1 host compatibility operating-system bases.
[group("test")]
test-compat-list:
    @just --justfile "{{ justfile_directory() }}/integration/Justfile" list-bases

# Run host compatibility in one L1 base, or across the complete OS matrix.
[group("test")]
test-compat base:
    @if [[ "{{ base }}" == all ]]; then \
        just --justfile "{{ justfile_directory() }}/integration/Justfile" compat; \
    else \
        VM_INTEGRATION_BASES="{{ base }}" just --justfile "{{ justfile_directory() }}/integration/Justfile" compat; \
    fi

# Run the host-safe Go suite with the race detector.
[group("test")]
test-race: _require-go
    go test -race ./...

# List the available reusable-library test keys.
[group("test")]
test-library-list:
    @bash "{{ justfile_directory() }}/library/run-test.sh" --list

# Run one reusable-library stack test against the selected local image state.
[group("test")]
test-library key: build
    bash "{{ justfile_directory() }}/library/run-test.sh" "{{ key }}"

# Run every reusable-library stack test against the selected local image state.
[group("test")]
test-library-all: build
    bash "{{ justfile_directory() }}/library/run-test.sh" --all

# Run Go's static analysis.
[group("check")]
vet: _require-go
    go vet ./...
    go -C tools/builder vet ./...

# Install the pinned third-party static analysis tools under build/tools.
[group("install")]
install-check-tools: _require-go
    just install-actionlint
    mkdir -p "{{ justfile_directory() }}/build/tools"
    GOBIN="{{ justfile_directory() }}/build/tools" GOTOOLCHAIN=go{{ go_version }} \
        go install github.com/securego/gosec/v2/cmd/gosec@{{ gosec_version }}
    touch "{{ justfile_directory() }}/build/tools/.gosec-{{ gosec_version }}"
    GOBIN="{{ justfile_directory() }}/build/tools" GOTOOLCHAIN=go{{ go_version }} \
        go install honnef.co/go/tools/cmd/staticcheck@{{ staticcheck_version }}
    touch "{{ justfile_directory() }}/build/tools/.staticcheck-{{ staticcheck_version }}"

# Install the pinned GitHub Actions workflow linter under build/tools.
[group("install")]
install-actionlint: _require-go
    mkdir -p "{{ justfile_directory() }}/build/tools"
    GOBIN="{{ justfile_directory() }}/build/tools" GOTOOLCHAIN=go{{ go_version }} \
        go install github.com/rhysd/actionlint/cmd/actionlint@{{ actionlint_version }}
    touch "{{ justfile_directory() }}/build/tools/.actionlint-{{ actionlint_version }}"

# Validate every GitHub Actions workflow and expression context.
[group("check")]
actionlint: _require-actionlint
    "{{ justfile_directory() }}/build/tools/actionlint"

# Scan Go code for security problems. Suppressions must be narrow and justified.
[group("check")]
gosec: _require-go _require-gosec
    "{{ justfile_directory() }}/build/tools/gosec" \
        -quiet -nosec-require-rules -nosec-require-justification ./...
    cd tools/builder && "{{ justfile_directory() }}/build/tools/gosec" \
        -quiet -nosec-require-rules -nosec-require-justification ./...

# Run the full configured Staticcheck suite.
[group("check")]
staticcheck: _require-go _require-staticcheck
    "{{ justfile_directory() }}/build/tools/staticcheck" ./...
    cd tools/builder && "{{ justfile_directory() }}/build/tools/staticcheck" ./...

# Verify that every Go source file has canonical formatting.
[group("check")]
check-fmt: _require-go
    #!/usr/bin/env bash
    set -euo pipefail

    unformatted="$(
        find "{{ justfile_directory() }}" \
            \( -path "{{ justfile_directory() }}/.git" \
                -o -path "{{ justfile_directory() }}/.state" \
                -o -path "{{ justfile_directory() }}/build" \
                -o -path "{{ justfile_directory() }}/integration/.work" \) -prune \
            -o -type f -name '*.go' -print0 \
            | xargs -0 gofmt -l
    )"
    if [[ -z "$unformatted" ]]; then
        echo "Go source formatting is complete."
        exit 0
    fi

    echo "Go source formatting is incomplete" >&2
    while IFS= read -r file; do
        echo "  source file: ${file#"{{ justfile_directory() }}/"}" >&2
    done <<<"$unformatted"
    echo "  hint: run 'just fmt', then retry the check" >&2
    exit 1

# Run the pull-request gate locally.
[group("check")]
check-ci: _require-go _require-actionlint _require-gosec _require-staticcheck check-examples
    "{{ justfile_directory() }}/build/tools/actionlint"
    just check-fmt
    "{{ justfile_directory() }}/scripts/check-license-headers.sh"
    "{{ justfile_directory() }}/scripts/check-library-ci.sh"
    bash "{{ justfile_directory() }}/scripts/check-library-plan.sh"
    "{{ justfile_directory() }}/scripts/check-library-workflow.sh"
    "{{ justfile_directory() }}/scripts/check-race-workflow.sh"
    bash "{{ justfile_directory() }}/scripts/check-clean-integration.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/scout-lifecycle/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/pxe-disk-integrity/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/pxe-kernel-unwrapping/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/pxe-lifecycle-interlock/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/rest-readiness/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/self-hosted-control-plane/test.sh"
    go test ./...
    go -C tools/builder test ./...
    go test -tags recoverytest ./...
    "{{ justfile_directory() }}/build/tools/gosec" \
        -quiet -nosec-require-rules -nosec-require-justification ./...
    cd tools/builder && "{{ justfile_directory() }}/build/tools/gosec" \
        -quiet -nosec-require-rules -nosec-require-justification ./...
    go vet ./...
    go -C tools/builder vet ./...
    go vet -tags recoverytest ./...
    "{{ justfile_directory() }}/build/tools/staticcheck" ./...
    cd tools/builder && "{{ justfile_directory() }}/build/tools/staticcheck" ./...
    mkdir -p build/bin
    go build -o build/bin/ ./...
    go -C tools/builder build -o ../../build/bin/library-builder .
    "{{ justfile_directory() }}/scripts/check-library-process-cleanup.sh"
    bash "{{ justfile_directory() }}/library/run-test.sh" --check

# Verify Apache-2.0 SPDX headers on first-party source and documentation.
[group("check")]
check-license:
    "{{ justfile_directory() }}/scripts/check-license-headers.sh"

# Validate every reusable-library test definition without starting a VM.
[group("check")]
check-library: build
    "{{ justfile_directory() }}/scripts/check-library-process-cleanup.sh"
    bash "{{ justfile_directory() }}/library/run-test.sh" --check

# Validate the L0 acceptance and L1 compatibility harnesses without booting a VM.
[group("check")]
check-acceptance: check-clean-integration
    just --justfile "{{ justfile_directory() }}/integration/Justfile" check

# Verify destructive integration cleanup against an isolated fixture.
[group("check")]
check-clean-integration:
    bash "{{ justfile_directory() }}/scripts/check-clean-integration.sh"

# Validate the NICo-local example without starting a VM.
[group("check")]
check-nico-local:
    bash "{{ justfile_directory() }}/examples/nico-local/tests/scout-lifecycle/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/pxe-disk-integrity/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/pxe-kernel-unwrapping/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/pxe-lifecycle-interlock/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/rest-readiness/test.sh"
    bash "{{ justfile_directory() }}/examples/nico-local/tests/self-hosted-control-plane/test.sh"

# Run every host-safe test, then direct-host functional acceptance.
[group("test")]
test-full: test
    just test-acceptance all

# Build deterministic Linux release archives from explicit source metadata.
[group("release")]
release-build version revision build_time source_date_epoch:
    VERSION="{{ version }}" REVISION="{{ revision }}" BUILD_TIME="{{ build_time }}" \
        SOURCE_DATE_EPOCH="{{ source_date_epoch }}" DIRTY=false \
        "{{ justfile_directory() }}/scripts/build-release.sh"

# Verify release contents, checksums, executable modes, architectures, and provenance.
[group("release")]
release-check version revision:
    VERSION="{{ version }}" REVISION="{{ revision }}" \
        "{{ justfile_directory() }}/scripts/check-release.sh"

# Install host dependencies and the root-owned production vm binary through vm.
[group("install")]
install-host: build
    sudo build/bin/vm host deps --install --build-tools
    sudo build/bin/vm host setup --apply --skip-deps --user-id "$(id -u)"
    @echo "Host installation complete. Run 'vm doctor' to verify device access."

# Build vm and authorize this checkout for rootless networking on Ubuntu.
[group("install")]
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

# Verify that a compatible Go toolchain is available.
[group("internal")]
_require-go:
    @command -v go >/dev/null || { echo "Go {{ go_version }} or newer is required to build vm." >&2; exit 1; }
    @required="{{ go_version }}"; installed="$(go env GOVERSION | sed 's/^go//')"; test "$(printf '%s\n%s\n' "$required" "$installed" | sort -V | head -n1)" = "$required" || { echo "Go $required or newer is required; found $installed." >&2; exit 1; }

# Verify that the pinned actionlint executable is installed.
[group("internal")]
_require-actionlint:
    @test -x "{{ justfile_directory() }}/build/tools/actionlint" && test -f "{{ justfile_directory() }}/build/tools/.actionlint-{{ actionlint_version }}" || { echo "actionlint {{ actionlint_version }} is required; run 'just install-actionlint'." >&2; exit 1; }

# Verify that the pinned gosec executable is installed.
[group("internal")]
_require-gosec:
    @test -x "{{ justfile_directory() }}/build/tools/gosec" && test -f "{{ justfile_directory() }}/build/tools/.gosec-{{ gosec_version }}" || { echo "gosec {{ gosec_version }} is required; run 'just install-check-tools'." >&2; exit 1; }

# Verify that the pinned Staticcheck executable is installed.
[group("internal")]
_require-staticcheck:
    @test -x "{{ justfile_directory() }}/build/tools/staticcheck" && test -f "{{ justfile_directory() }}/build/tools/.staticcheck-{{ staticcheck_version }}" || { echo "Staticcheck {{ staticcheck_version }} is required; run 'just install-check-tools'." >&2; exit 1; }

# Verify that a usable Docker daemon is available.
[group("internal")]
_require-docker:
    @command -v docker >/dev/null || { echo "Docker is required for the OCI registry compatibility test." >&2; exit 1; }
    @docker info >/dev/null || { echo "A running Docker daemon is required for the OCI registry compatibility test." >&2; exit 1; }
