#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Render the acceptance manifest and check public CLI output."""

import argparse
import json
import re
import sys
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    render = commands.add_parser("render")
    render.add_argument("path", type=Path)
    render.add_argument("reference")
    render.add_argument("arch", choices=["x86_64", "aarch64"])
    recipe = commands.add_parser("recipe")
    recipe.add_argument("path", type=Path)
    recipe.add_argument("arch", choices=["x86_64", "aarch64"])
    machines = commands.add_parser("machines")
    machines.add_argument("directory", type=Path)
    machines.add_argument("expected_hash")
    machines.add_argument("reference")
    machines.add_argument("--previous", type=Path)
    count = commands.add_parser("requests")
    count.add_argument("log", type=Path)
    count.add_argument("path")
    args = parser.parse_args()

    if args.command == "recipe":
        # Reserved metadata is literal in the final, cached build context.
        content, count = re.subn(
            r'^  vm_arch\s*= "x86_64"$',
            "  vm_arch       = " + json.dumps(args.arch),
            args.path.read_text(),
            flags=re.MULTILINE,
        )
        if count != 1:
            raise ValueError("expected one architecture metadata field in the recipe")
        args.path.write_text(content)
    elif args.command == "render":
        # JSON-quoted scalars are valid YAML and avoid shell substitution.
        config = 'version: "0.7"\nname: stack-publishing\nvms:\n'
        for name in ("controller", "worker"):
            config += f"""  {name}:
    arch: {args.arch}
    accelerator: kvm
    cpu_model: host
    cpus: 1
    memory_mib: 1024
    nics: []
    wait_ready: true
    image:
      tag: {json.dumps(args.reference)}
      build:
        path: ./images/node
        args:
          test_arch: {json.dumps(args.arch)}
"""
        args.path.write_text(config)
    elif args.command == "requests":
        suffix = " GET " + args.path
        print(sum(line.rstrip().endswith(suffix) for line in args.log.read_text().splitlines()))
    else:
        identities = []
        for name in ("controller", "worker"):
            machine = json.loads((args.directory / f"{name}.json").read_text())
            expected = {
                "name": name,
                "image": args.reference,
                "image_hash": args.expected_hash,
                "state": "running",
            }
            for key, value in expected.items():
                if machine.get(key) != value:
                    raise ValueError(f"{name}: expected {key}={value!r}, got {machine.get(key)!r}")
            if machine.get("runtime", {}).get("accelerator") != "kvm":
                raise ValueError(f"{name}: expected a KVM runtime")
            identities.append(machine["id"])
            if args.previous:
                previous = json.loads((args.previous / f"{name}.json").read_text())
                for key in ("id", "disk_path", "created_at"):
                    if machine.get(key) != previous.get(key):
                        raise ValueError(f"{name}: repeated up changed {key}")
                if machine["runtime"]["generation"] != previous["runtime"]["generation"]:
                    raise ValueError(f"{name}: repeated up restarted the VM")
        if len(set(identities)) != 2:
            raise ValueError("the two VM entries resolved to the same machine")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, KeyError) as error:
        print(f"stack-publishing: {error}", file=sys.stderr)
        sys.exit(1)
