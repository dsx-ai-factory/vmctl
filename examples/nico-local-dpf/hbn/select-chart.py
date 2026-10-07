#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Select stock HBN in NICo deployment inputs; never edit generated workloads."""

import argparse
import json
import re
import sys
import tomllib

import yaml


def site_config(document, selection):
    if document.get("kind") != "ConfigMap":
        raise ValueError("expected the NICo site ConfigMap")
    configs = [key for key in document["data"] if key.endswith("site-config.toml")]
    if not configs:
        raise ValueError("site ConfigMap contains no site-config.toml")
    fields = dict(zip(("helm_repo_url", "helm_chart", "helm_version"), selection))
    for key in configs:
        original = document["data"][key]
        # Parse before/after, but retain comments, formatting and unrelated TOML.
        native = tomllib.loads(original)
        hbn = native["dpf"]["services"]["doca_hbn"]
        if not all(field in hbn for field in fields):
            raise ValueError("HBN site configuration is missing explicit chart fields")
        inside = False
        counts = dict.fromkeys(fields, 0)
        lines = []
        for line in original.splitlines(keepends=True):
            if re.match(r"\s*\[", line):
                inside = bool(re.fullmatch(r"\s*\[dpf.services.doca_hbn\]\s*(?:#.*)?", line))
            match = re.match(r"([ \t]*)(helm_repo_url|helm_chart|helm_version)\s*=", line)
            if inside and match:
                field = match[2]
                counts[field] += 1
                line = f"{match[1]}{field} = {json.dumps(fields[field])}" + ("\n" if line.endswith("\n") else "")
            lines.append(line)
        if any(count != 1 for count in counts.values()):
            raise ValueError("expected one explicit HBN chart selection table")
        updated = "".join(lines)
        hbn.update(fields)
        if tomllib.loads(updated) != native:
            raise ValueError("chart selection unexpectedly changed other site configuration")
        document["data"][key] = updated
    return document


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.parse_args()
    try:
        document = yaml.safe_load(sys.stdin)
        result = site_config(document, ("https://helm.ngc.nvidia.com/nvidia/doca", "doca-hbn", "3.4.0"))
        json.dump(result, sys.stdout)
        sys.stdout.write("\n")
    except (OSError, ValueError, KeyError, TypeError, AttributeError, yaml.YAMLError):
        # Inputs may contain credentials: never echo parser excerpts or config.
        print("Cannot select stock HBN: unexpected input configuration.", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
