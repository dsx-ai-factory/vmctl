#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $# == 2 && -f $1 && -d $2 ]] || {
  echo 'usage: build-linked.sh PINNED_SOURCE_ARCHIVE EMPTY_OUTPUT_DIRECTORY' >&2
  exit 2
}
archive=$(realpath -- "$1")
output=$(realpath -- "$2")
[[ -z $(ls -A "$output") ]] || { echo 'output directory must be empty' >&2; exit 1; }
slice_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$slice_dir/../../.." && pwd)
printf '%s  %s\n' eaa6af2f4c69ca09a27561252ddc55c5f0c3d42d18002967e22f76ae94f42097 "$archive" | sha256sum -c -
go_binary=$(cd "$repo_root" && go env GOROOT)/bin/go
[[ $("$go_binary" env GOVERSION) == go1.26.7 ]] || { echo 'build requires the repository Go 1.26.7 toolchain' >&2; exit 1; }
case $("$go_binary" env GOHOSTARCH) in amd64|arm64) ;; *) echo 'unsupported native test architecture' >&2; exit 1 ;; esac
work=$(mktemp -d /tmp/nico-cni-linked-build.XXXXXXXX)
printf 'Linked build work directory: %s\n' "$work"
# Keep failed-build evidence; this directory contains no credentials.
install -d "$work/archive" "$work/gopath/src/github.com/k8snetworkplumbingwg"
tar -xzf "$archive" -C "$work/archive"
upstream=$work/gopath/src/github.com/k8snetworkplumbingwg/ovs-cni
mv "$work/archive/src" "$upstream"
# A scoped common vendor parent serves both Go entrypoints without shadowing
# GOROOT's own vendored packages, unlike GOPATH/src/vendor.
vendor=$work/gopath/src/github.com/vendor
mv "$upstream/vendor" "$vendor"
(
  cd "$work/gopath"
  rg --files -g '*.go' | LC_ALL=C sort | xargs sha256sum
) > "$work/archive-go.sha256"

while IFS=$'\t' read -r module asset digest; do
  module_path=${module%@*}
  metadata=$work/$(printf '%s' "$module" | tr '/@' '__').json
  if [[ ! -f $metadata ]]; then
    # Explicit versions, public proxy only, no direct/VCS fallback and no
    # updates to this repository's go.mod/go.sum.
    (cd "$work" && GOWORK=off GO111MODULE=on GOTOOLCHAIN=local \
      GOPROXY=https://proxy.golang.org GONOPROXY=none GOSUMDB=sum.golang.org \
      "$go_binary" mod download -json "$module") > "$metadata"
  fi
  module_dir=$(jq -er '.Dir' "$metadata")
  target=$vendor/$module_path/$asset
  [[ -d $(dirname "$target") && ! -e $target && $asset != *.go ]]
  printf '%s  %s\n' "$digest" "$module_dir/$asset" | sha256sum -c -
  install -m 0644 "$module_dir/$asset" "$target"
done < "$slice_dir/assets.tsv"
(cd "$work/gopath" && sha256sum --quiet -c "$work/archive-go.sha256")

checkout=$work/gopath/src/github.com/nvidia-dev/vmctl
install -d "$checkout"
tar -C "$repo_root" -cf - examples/nico-local-dpf/src/ovs-cni internal/diagnostic |
  tar -xf - -C "$checkout"
export GOTOOLCHAIN=local GO111MODULE=off GOPROXY=off GOPATH=$work/gopath
# Build the control executable before applying example-owned changes.
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$go_binary" build -buildvcs=false -trimpath \
  -tags=no_openssl -o "$output/ovs-stock-rebuilt" github.com/k8snetworkplumbingwg/ovs-cni/cmd/plugin
(cd "$work/gopath" && sha256sum --quiet -c "$work/archive-go.sha256")
# Fail closed on changed context, rather than fuzzing onto another version.
patch --batch --forward --fuzz=0 --dry-run -p1 -d "$upstream" < "$slice_dir/patches/0001-owned-port-cleanup.patch"
patch --batch --forward --fuzz=0 -p1 -d "$upstream" < "$slice_dir/patches/0001-owned-port-cleanup.patch"
(cd "$work/gopath" && rg --files -g '*.go' | LC_ALL=C sort | xargs sha256sum) > "$work/patched-go.sha256"
"$go_binary" test -buildvcs=false -race -run '^TestCleanup' -tags=no_openssl github.com/k8snetworkplumbingwg/ovs-cni/pkg/ovsdb
package=github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/ovs-cni
"$go_binary" test -buildvcs=false -race -tags=ovs_cni_linked,no_openssl "$package"
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 "$go_binary" build -buildvcs=false -trimpath \
  -tags=ovs_cni_linked,no_openssl -o "$output/ovs" "$package"
(cd "$work/gopath" && sha256sum --quiet -c "$work/patched-go.sha256")
# Ship the exact complete source/build inputs alongside the binary. The base
# image's original source archive, marker and mirror plugins remain intact.
tar -czf "$output/nico-ovs-cni-source.tar.gz" -C "$work/gopath" src \
  -C "$slice_dir" build-linked.sh assets.tsv Containerfile patches README.md -C "$work" archive-go.sha256 patched-go.sha256
install -m 0644 "$slice_dir/Containerfile" "$output/Containerfile"
(cd "$output" && sha256sum ovs ovs-stock-rebuilt nico-ovs-cni-source.tar.gz) | tee "$output/SHA256SUMS"
printf 'PASS: source-linked ARM64 CNI built with verified archive and tracked cleanup patch\n'
