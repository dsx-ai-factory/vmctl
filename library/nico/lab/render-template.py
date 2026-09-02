#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import os
import pathlib
import re
import sys


def main() -> None:
    if len(sys.argv) != 2:
        raise ValueError("usage: nico-local-render-template TEMPLATE")
    contents = pathlib.Path(sys.argv[1]).read_text(encoding="utf-8")
    names = sorted(set(re.findall(r"@([A-Z][A-Z0-9_]*)@", contents)))
    for name in names:
        value = os.environ.get(name)
        if value is None or value == "":
            raise ValueError(f"{name} is required to render {sys.argv[1]}")
        if "\n" in value or "\r" in value:
            raise ValueError(f"{name} contains an unsupported newline")
        contents = contents.replace(f"@{name}@", value)
    unresolved = re.search(r"@[A-Z][A-Z0-9_]*@", contents)
    if unresolved:
        raise ValueError(f"unresolved template token: {unresolved.group(0)}")
    sys.stdout.write(contents)


if __name__ == "__main__":
    main()
