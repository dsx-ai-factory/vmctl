#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT

set -euo pipefail

here=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
fixture=$(mktemp -d "${TMPDIR:-/tmp}/vm-package-vmm.XXXXXXXX")
trap 'rm -rf -- "$fixture"' EXIT
export PATH="$fixture/tools:$PATH"
export VMM_TEST_CACHE="$fixture/build cache"
runtime="$VMM_TEST_CACHE/previous"
mkdir -p "$fixture/tools" "$runtime/bin" "$runtime/share"

# The builder is a stub. The executable fixtures are inert data.
cat > "$fixture/tools/vm" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
[[ $# == 3 && "$1" == host && "$2" == qemu-build && "$3" == "$VMM_TEST_CACHE" ]]
printf '%s/previous\n' "$3"
SH
chmod +x "$fixture/tools/vm"
printf 'fixture\n' > "$runtime/bin/qemu-system-aarch64"
chmod +x "$runtime/bin/qemu-system-aarch64"
ln "$runtime/bin/qemu-system-aarch64" "$runtime/bin/qemu-system-x86_64"
printf 'data\n' > "$runtime/share/data"
ln -s data "$runtime/share/link"
python3 - "$runtime" <<'PY'
import hashlib
import json
from pathlib import Path
import sys

root = Path(sys.argv[1])
files = {file.relative_to(root).as_posix(): hashlib.sha256(file.read_bytes()).hexdigest()
         for file in root.rglob("*") if file.is_file() and not file.is_symlink()}
files["share/link"] = hashlib.sha256(b"symlink:data").hexdigest()
metadata = dict(build_id="a" * 64, host_architecture="arm64", version="10.2.4", files=files)
(root / "vmctl-runtime.json").write_text(json.dumps(metadata))
PY

bash "$here/package-vmm.sh" build "$VMM_TEST_CACHE" "$fixture/first.tar.gz" > "$fixture/first.json"
touch -t 200001010000 "$runtime/share/data"
bash "$here/package-vmm.sh" pack "$runtime" "$fixture/second.tar.gz" > "$fixture/second.json"
cmp "$fixture/first.tar.gz" "$fixture/second.tar.gz"
python3 - "$fixture" <<'PY'
import hashlib
import json
from pathlib import Path
import sys
import tarfile

root = Path(sys.argv[1])
for name in ("first", "second"):
    path = root / f"{name}.tar.gz"
    report = json.loads((root / f"{name}.json").read_text())
    assert report == dict(archive=str(path), build_id="a" * 64, version="10.2.4",
                          host_architecture="arm64", sha256=hashlib.sha256(path.read_bytes()).hexdigest())
    with tarfile.open(path, "r:gz") as archive:
        manifest = json.load(archive.extractfile("vmctl-runtime.json"))
        assert report["build_id"] == manifest["build_id"]
        assert set(archive.getnames()) == set(manifest["files"]) | {"bin", "share", "vmctl-runtime.json"}
        assert archive.getmember("share/link").issym()
        assert archive.getmember("share/link").linkname == "data"
        for binary in ("bin/qemu-system-x86_64", "bin/qemu-system-aarch64"):
            member = archive.getmember(binary)
            assert member.isfile() and member.mode & 0o111
PY

reject_archive() {
  if bash "$here/package-vmm.sh" pack "$runtime" "$fixture/rejected.tar.gz" > "$fixture/log" 2>&1; then
    printf 'Packaging accepted an invalid runtime.\n  expected error: %s\n' "$1" >&2
    exit 1
  fi
  grep -Fq -- "$1" "$fixture/log"
  [[ ! -e "$fixture/rejected.tar.gz" ]]
}

printf 'tampered\n' > "$runtime/share/data"
reject_archive 'runtime inventory mismatch at share/data'
printf 'data\n' > "$runtime/share/data"
ln -sfn ../../outside "$runtime/share/link"
printf 'outside\n' > "$VMM_TEST_CACHE/outside"
reject_archive 'unsafe runtime symlink at share/link'
printf 'VMM packaging checks passed.\n'
