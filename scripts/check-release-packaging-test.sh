#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT

set -euo pipefail
repository=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
fixture=$(mktemp -d "${TMPDIR:-/tmp}/vm-release-packaging-test.XXXXXX")
trap 'rm -rf -- "$fixture"' EXIT
mkdir -p "$fixture/scripts" "$fixture/packaging/release" "$fixture/bin"
cp "$repository/scripts/build-release.sh" "$repository/scripts/check-release.sh" "$fixture/scripts/"
cp "$repository/packaging/release/README.md" "$fixture/packaging/release/README.md"
printf 'Source checkout instructions must not be packaged.\n' > "$fixture/README.md"
printf 'Fixture license\n' > "$fixture/LICENSE"

# Exercise the real archive builder and checker, replacing only Go compilation
# and metadata inspection. No host setup or VM commands are executed.
cat > "$fixture/bin/go" <<'GO'
#!/usr/bin/env bash
set -euo pipefail
if [[ "$1" == version && "$2" == -m ]]; then
  case "$3" in
    *linux-amd64*) arch=amd64 ;;
    *linux-arm64*) arch=arm64 ;;
    *) exit 2 ;;
  esac
  printf 'build GOARCH=%s\nbuild -trimpath=true\n' "$arch"
  exit 0
fi
while (($#)); do
  if [[ "$1" == -o ]]; then
    shift
    cat > "$1" <<'VM'
#!/usr/bin/env bash
printf '{"version":"1.0.0","revision":"abcdef1234567","dirty":false}\n'
VM
    exit 0
  fi
  shift
done
exit 2
GO
chmod +x "$fixture/bin/go"
export PATH="$fixture/bin:$PATH"
export VERSION=1.0.0 REVISION=abcdef1234567 BUILD_TIME=2026-10-19T00:00:00Z SOURCE_DATE_EPOCH=1792368000
export OUTPUT_DIR="$fixture/dist"
bash "$fixture/scripts/build-release.sh"
for arch in amd64 arm64; do
  tar -xOf "$OUTPUT_DIR/vm-1.0.0-linux-$arch.tar.gz" "vm-1.0.0-linux-$arch/README.md" > "$fixture/actual-readme"
  cmp "$fixture/packaging/release/README.md" "$fixture/actual-readme"
done
bash "$fixture/scripts/check-release.sh"

# The checker must compare the packaged instructions, not the checkout README.
printf 'Changed source-only instructions\n' > "$fixture/README.md"
bash "$fixture/scripts/check-release.sh"
printf '\nChanged archive installation instructions\n' >> "$fixture/packaging/release/README.md"
if bash "$fixture/scripts/check-release.sh" > "$fixture/rejected.log" 2>&1; then
  printf 'Release checker accepted mismatched archive instructions\n' >&2
  exit 1
fi
printf 'Release archive README regression passed.\n'

cat > "$fixture/bin/gh" <<'GH'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$@" > "$GH_ARGS"
GH
chmod +x "$fixture/bin/gh"

export VM_RELEASE_VERSION=0.1.0-alpha.1
export GITHUB_REF_NAME="v${VM_RELEASE_VERSION}"
unset VM_RELEASE_TAG
export GITHUB_SERVER_URL=https://github.com
export GITHUB_REPOSITORY=dsx-ai-factory/vmctl
export GH_ARGS="$fixture/release-args"
for arch in amd64 arm64; do
  cp "$OUTPUT_DIR/vm-1.0.0-linux-$arch.tar.gz" "$OUTPUT_DIR/vm-${VM_RELEASE_VERSION}-linux-$arch.tar.gz"
done

bash "$repository/scripts/publish-release.sh"
cat > "$fixture/expected-release-args" <<EOF
release
create
v0.1.0-alpha.1
$OUTPUT_DIR/SHA256SUMS
$OUTPUT_DIR/vm-0.1.0-alpha.1-linux-amd64.tar.gz
$OUTPUT_DIR/vm-0.1.0-alpha.1-linux-arm64.tar.gz
--verify-tag
--title
vm 0.1.0-alpha.1
--notes
See the [changelog for vm 0.1.0-alpha.1](https://github.com/dsx-ai-factory/vmctl/blob/v0.1.0-alpha.1/CHANGELOG.md).
--prerelease
--latest=false
EOF
cmp "$fixture/expected-release-args" "$GH_ARGS"

# A manual run has a branch ref and supplies the release tag separately.
export GITHUB_REF_NAME=main VM_RELEASE_TAG="v${VM_RELEASE_VERSION}"
bash "$repository/scripts/publish-release.sh"
cmp "$fixture/expected-release-args" "$GH_ARGS"
printf 'Release notes point to the changelog at the prerelease tag.\n'

cat > "$fixture/bin/gh" <<'GH'
#!/usr/bin/env bash
set -euo pipefail
printf '[%s]' "$@" >> "$GH_ARGS"
printf '\n' >> "$GH_ARGS"
if [[ "$3" == POST && "$4" == repos/*/git/tags ]]; then
  printf 'abcdef0123456789abcdef0123456789abcdef01\n'
fi
GH

export VM_RELEASE_REVISION=0123456789abcdef0123456789abcdef01234567
: > "$GH_ARGS"
bash "$repository/scripts/create-release-tag.sh"
cat > "$fixture/expected-tag-args" <<'EOF'
[api][--method][POST][repos/dsx-ai-factory/vmctl/git/tags][-f][tag=v0.1.0-alpha.1][-f][message=vmctl v0.1.0-alpha.1][-f][object=0123456789abcdef0123456789abcdef01234567][-f][type=commit][--jq][.sha]
[api][--method][POST][repos/dsx-ai-factory/vmctl/git/refs][-f][ref=refs/tags/v0.1.0-alpha.1][-f][sha=abcdef0123456789abcdef0123456789abcdef01][--silent]
EOF
cmp "$fixture/expected-tag-args" "$GH_ARGS"
printf 'Manual release creates an annotated tag for the validated commit.\n'
