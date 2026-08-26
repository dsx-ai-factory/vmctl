#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

readonly REPOSITORY_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
readonly EXPECTED_MODULE="github.com/nvidia-dev/vmctl"
status=0

report() {
  printf 'Source consistency check failed: %s\n' "$1" >&2
  status=1
}

module_path=$(awk '$1 == "module" { print $2; exit }' "$REPOSITORY_DIR/go.mod")
if [[ "$module_path" != "$EXPECTED_MODULE" ]]; then
  report "go.mod module is '$module_path'; expected '$EXPECTED_MODULE'"
fi

repository_name=${module_path#github.com/}
for document in README.md RELEASE.md; do
  if ! grep -F -- "-R $repository_name" "$REPOSITORY_DIR/$document" >/dev/null; then
    report "$document does not use release repository '$repository_name'"
  fi
done

linked_package=$(sed -n 's/^readonly package="\([^"]*\)"/\1/p' \
  "$REPOSITORY_DIR/scripts/build-release.sh")
if [[ "$linked_package" != "$module_path/internal/buildinfo" ]]; then
  report "release linker package is '$linked_package'; expected '$module_path/internal/buildinfo'"
fi

former_module_references=$(find "$REPOSITORY_DIR/cmd" "$REPOSITORY_DIR/internal" \
  "$REPOSITORY_DIR/integration" "$REPOSITORY_DIR/examples" \
  -type f -name '*.go' -exec grep -Hn -F 'github.com/awrenn/vm' {} + || true)
if [[ -n "$former_module_references" ]]; then
  printf '%s\n' "$former_module_references" >&2
  report "Go sources still reference the former module path"
fi

development_version=$(sed -n \
  's/^const developmentVersion = "\([^"]*\)"/\1/p' \
  "$REPOSITORY_DIR/internal/buildinfo/info.go")
if [[ ! "$development_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+-[0-9A-Za-z][0-9A-Za-z.-]*$ ]]; then
  report "checked-in version '$development_version' is not a semantic-version prerelease"
fi
for document in README.md docs/README.md TODO/README.md TODO/release-and-compatibility.md; do
  if ! grep -F -- "\`$development_version\`" "$REPOSITORY_DIR/$document" >/dev/null; then
    report "$document does not identify checkout builds as '$development_version'"
  fi
done

toolchain_version=$(awk '$1 == "toolchain" { sub(/^go/, "", $2); print $2; exit }' \
  "$REPOSITORY_DIR/go.mod")
recipe_version=$(sed -n 's/^go_version := "\([^"]*\)"/\1/p' \
  "$REPOSITORY_DIR/Justfile")
if [[ "$recipe_version" != "$toolchain_version" ]]; then
  report "Justfile Go version is '$recipe_version'; go.mod toolchain is '$toolchain_version'"
fi
if ! grep -F -- "report Go $toolchain_version for Linux on amd64" \
    "$REPOSITORY_DIR/GETTING_STARTED.md" >/dev/null; then
  report "GETTING_STARTED.md does not name the go.mod toolchain '$toolchain_version'"
fi

language_version=$(awk '$1 == "go" { print $2; exit }' "$REPOSITORY_DIR/go.mod")
minimum_version=${language_version%.*}
if ! grep -F -- "expects Go $minimum_version or" "$REPOSITORY_DIR/README.md" >/dev/null; then
  report "README.md does not name the go.mod minimum Go line '$minimum_version'"
fi

if grep -F -- 'During the incremental migration, the runtime exposes' \
    "$REPOSITORY_DIR/docs/design.md" >/dev/null; then
  report "docs/design.md still describes the removed legacy store exposure"
fi

if ! grep -F -- 'Formats 0.1, 0.2, and 0.3 have explicit quoted markers' \
    "$REPOSITORY_DIR/TODO/release-and-compatibility.md" >/dev/null; then
  report "release plan does not list every accepted stack format"
fi

if [[ "$status" != 0 ]]; then
  exit "$status"
fi
printf 'Repository identity, version, toolchain, formats, and boundary documentation are consistent.\n'
