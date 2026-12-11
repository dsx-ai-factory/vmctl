#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
set -euo pipefail

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
fixture="$scratch/repo"
mkdir -p "$fixture/scripts" "$fixture/packaging/apparmor" "$fixture/library/network/tor"
cp "$script_dir/check-license-headers.sh" "$fixture/scripts/"
copyright='SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.'
license='SPDX-License-Identifier: MIT'
cp "$script_dir/../LICENSE" "$fixture/"
printf '%s\n' 'This project is currently not accepting contributions.' > "$fixture/CONTRIBUTING.md"
printf '# %s\n# %s\n' "$copyright" "$license" > "$fixture/packaging/apparmor/usr.local.bin.vm"
config="$fixture/library/network/tor/frr.conf"

for prefix in '!' '#'; do
  printf '%s %s\n%s %s\n' "$prefix" "$copyright" "$prefix" "$license" > "$config"
  bash "$fixture/scripts/check-license-headers.sh"
done

assert_rejected() {
  if bash "$fixture/scripts/check-license-headers.sh" > "$scratch/output" 2>&1; then
    printf 'License check accepted %s\n' "$1" >&2
    exit 1
  fi
  if ! grep -Fq "Missing or misplaced MIT header: $2" "$scratch/output"; then
    cat "$scratch/output" >&2
    exit 1
  fi
}

mkdir -p "$fixture/docs" "$fixture/integration/tests/example" \
  "$fixture/internal/installermedia/testdata"
printf '\211PNG\r\n\032\n' > "$fixture/docs/diagram.png"
printf 'module example.invalid/test\n' > "$fixture/go.mod"
printf 'version = 1\n' > "$fixture/docs/uv.lock"
printf 'launcher\n' > "$fixture/integration/tests/example/l1-topology"
printf '4d5a\n' > "$fixture/internal/installermedia/testdata/installer.efi.hex"
bash "$fixture/scripts/check-license-headers.sh"
printf 'SPDX-License-Identifier: GPL-2.0-or-later\n' >> "$fixture/go.mod"
assert_rejected 'conflicting SPDX metadata on a module manifest' go.mod
printf 'module example.invalid/test\n' > "$fixture/go.mod"
printf 'int main(void) { return 0; }\n' > "$fixture/internal/installermedia/testdata/helper.c"
assert_rejected 'source code in a test-data directory without a header' internal/installermedia/testdata/helper.c
rm "$fixture/internal/installermedia/testdata/helper.c"

printf '! %s\n' "$copyright" > "$config"
assert_rejected 'an FRR header without a license' library/network/tor/frr.conf
printf '! %s\n! SPDX-License-Identifier: BSD-3-Clause\n' "$copyright" > "$config"
assert_rejected 'an FRR header with the wrong license' library/network/tor/frr.conf
printf '! %s\n! %s\n' "$copyright" "$license" > "$config"
mv "$config" "$fixture/library/network/tor/networkd.conf"
assert_rejected 'FRR comments in a non-FRR configuration' library/network/tor/networkd.conf
rm "$fixture/library/network/tor/networkd.conf"
json="$fixture/library/network/tor/loopback.conf"
printf '{"type":"loopback"}\n' > "$json"
assert_rejected 'JSON without a license sidecar' library/network/tor/loopback.conf
printf '%s\n%s\n' "$copyright" "$license" > "$json.license"
bash "$fixture/scripts/check-license-headers.sh"
printf '%s\nSPDX-License-Identifier: BSD-3-Clause\n' "$copyright" > "$json.license"
assert_rejected 'a sidecar with the wrong license' library/network/tor/loopback.conf.license
printf '%s\n' "$license" > "$json.license"
assert_rejected 'a sidecar without copyright' library/network/tor/loopback.conf.license
# Source added by the documentation site must participate in header checks.
printf '%s\n%s\n' "$copyright" "$license" > "$json.license"
for name in docs.toml template.html; do
  file="$fixture/$name"
  printf 'unlicensed fixture\n' > "$file"
  assert_rejected 'documentation source without a header' "$name"
  if [[ "$name" == *.html ]]; then
    printf '<!--\n%s\n%s\n-->\n' "$copyright" "$license" > "$file"
  else
    printf '# %s\n# %s\n' "$copyright" "$license" > "$file"
  fi
  bash "$fixture/scripts/check-license-headers.sh"
  rm "$file"
done
for name in source.c source.h source.inc source.patch '.arbitrary file'; do
  printf 'unlicensed fixture\n' > "$fixture/$name"
  assert_rejected 'a previously skipped file without a license' "$name"
  case "$name" in
    source.c|source.h|source.inc)
      printf '/*\n * %s\n * %s\n */\n' "$copyright" "$license" > "$fixture/$name"
      ;;
    *)
      printf '%s\n%s\n' "$copyright" "$license" > "$fixture/$name.license"
      ;;
  esac
  bash "$fixture/scripts/check-license-headers.sh"
done
printf '# %s\n# SPDX-License-Identifier: GPL-2.0-or-later\n' "$copyright" > "$fixture/source.patch"
assert_rejected 'a GPL patch with a contradictory MIT sidecar' source.patch
rm "$fixture/source.patch" "$fixture/source.patch.license"

ln -s source.c "$fixture/source-link"
assert_rejected 'a symlink without its own license sidecar' source-link
printf '%s\n%s\n' "$copyright" "$license" > "$fixture/source-link.license"
bash "$fixture/scripts/check-license-headers.sh"

# Exercise index mode without a Git repository in this fixture.
mkdir "$fixture/.git" "$scratch/bin"
cat > "$scratch/bin/git" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ $# == 5 && $1 == -C && $3 == ls-files && $4 == --cached && $5 == -z ]]
cat -- "$(dirname -- "$2")/index"
EOF
chmod +x "$scratch/bin/git"
export PATH="$scratch/bin:$PATH"
printf '%s\0' LICENSE scripts/check-license-headers.sh '.arbitrary file' > "$scratch/index"
assert_rejected 'an untracked sidecar for a tracked file' '.arbitrary file'
printf '%s\0' '.arbitrary file.license' >> "$scratch/index"
printf 'unlicensed untracked output\n' > "$fixture/untracked-output"
bash "$fixture/scripts/check-license-headers.sh"

printf '%s\n' 'License header format regression tests passed.'
