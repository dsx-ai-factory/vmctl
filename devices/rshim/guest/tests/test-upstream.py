#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Compile actual pinned upstream boot functions with fake device callbacks."""
import hashlib
import os
from pathlib import Path
import selectors
import subprocess
import tarfile
import tempfile

here = Path(__file__).resolve().parent.parent
archive = Path(os.environ["RSHIM_SOURCE_ARCHIVE"])
pins = dict(line.split("=", 1) for line in (here / "source.env").read_text().splitlines()
            if line and not line.startswith("#"))
assert hashlib.sha256(archive.read_bytes()).hexdigest() == pins["RSHIM_SOURCE_SHA256"], "source SHA256 mismatch"

def function(source, signature):
    start = source.index(signature)
    opening = source.index("{", start)
    depth = 1
    end = opening + 1
    while depth:
        depth += (source[end] == "{") - (source[end] == "}")
        end += 1
    return source[start:end]

with tempfile.TemporaryDirectory() as directory:
    work = Path(directory)
    with tarfile.open(archive) as source_archive:
        source_archive.extractall(work, filter="data")
    source = work / ("rshim-user-space-" + pins["RSHIM_REVISION"])
    if not os.environ.get("RSHIM_TEST_PRISTINE"):
        subprocess.run(["patch", "--batch", "--forward", "--fuzz=0", "-p1"],
                       cwd=source, stdin=(here / "rshim-vmctl-dma.patch").open(),
                       stdout=subprocess.DEVNULL, check=True)
    code = (source / "src/rshim.c").read_text()
    functions = "\n\n".join(function(code, name) for name in
                            ("int rshim_boot_write(", "void rshim_boot_release("))
    fixture = (here / "tests/upstream-harness.c").read_text()
    harness = work / "harness.c"
    harness.write_text(fixture.replace("/* UPSTREAM_FUNCTIONS */", functions))
    binary = work / "test"
    subprocess.run([os.environ.get("CC", "cc"), "-std=c11", "-Wall", "-Wextra",
                    "-Werror", "-Wno-sign-compare", "-g", "-fsanitize=address,undefined",
                    "-I" + str(here / "src"), "-I" + str(here / "tests"),
                    str(here / "src/rshim_dma.c"), str(harness), "-pthread", "-o", str(binary)], check=True)
    subprocess.run([binary], check=True)
    if not os.environ.get("RSHIM_TEST_PRISTINE"):
        # Exercise the actual foreground buffering block with a pipe: output
        # must arrive while the process is still alive and waiting on stdin.
        start = code.index("  /* Continuing foreground paths")
        stop = code.index("  /* Load configuration. */", start)
        harness.write_text("#include <stdio.h>\n#include <unistd.h>\n"
                           "int main(void) { int rshim_daemon_mode = 0;\n" + code[start:stop] +
                           'puts("foreground-ready"); char input; return read(0, &input, 1) != 1; }\n')
        subprocess.run([os.environ.get("CC", "cc"), "-Wall", "-Wextra", "-Werror",
                        str(harness), "-o", str(binary)], check=True)
        child = subprocess.Popen([binary], stdin=subprocess.PIPE, stdout=subprocess.PIPE)
        try:
            with selectors.DefaultSelector() as selector:
                selector.register(child.stdout, selectors.EVENT_READ)
                assert selector.select(timeout=2), "foreground log stayed buffered while daemon was alive"
            assert child.stdout.readline() == b"foreground-ready\n"
            assert child.poll() is None
        finally:
            child.communicate(b"\n", timeout=5)
        assert child.returncode == 0
        print("Actual foreground logging regression test passed")
        pci = (source / "src/rshim_pcie.c").read_text()
        functions = "\n\n".join(function(pci, name) for name in (
            "static void rshim_pcie_mmap_release_locked(",
            "static void rshim_pcie_mmap_release(",
            "static ssize_t rshim_pcie_boot_write("))
        fixture = (here / "tests/lifetime-harness.c").read_text()
        harness.write_text(fixture.replace("/* UPSTREAM_FUNCTIONS */", functions))
        subprocess.run([os.environ.get("CC", "cc"), "-std=c11", "-Wall", "-Wextra",
                        "-Werror", "-Wno-sign-compare", "-g", "-fsanitize=address,undefined",
                        "-I" + str(here / "src"), str(here / "src/rshim_dma.c"),
                        str(harness), "-pthread", "-o", str(binary)], check=True)
        subprocess.run([binary], check=True)
