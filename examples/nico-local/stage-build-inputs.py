#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Materialize generated payloads inside a recipe before vm hashes its context."""
import importlib.util
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile


def stage(recipe, environment):
    manifest = recipe / 'build-inputs.json'
    if not manifest.is_file():
        return
    inputs = json.loads(manifest.read_text())
    # Validate every input before replacing the previous complete payload set.
    sources = []
    for name, item in inputs.items():
        value = environment.get('PKR_VAR_' + name)
        if item['kind'] == 'go-source':
            value = str(Path(__file__).resolve().parents[2])
        if not value:
            raise ValueError(f'missing build input: PKR_VAR_{name}')
        source = Path(value)
        target = Path(item['path'])
        if target.parts[:1] != ('inputs',) or '..' in target.parts or target.is_absolute():
            raise ValueError(f'build input must be beneath inputs/: {target}')
        if item['kind'] in ('directory', 'go-source'):
            if not source.is_dir():
                raise ValueError(f'expected build input directory: {source}')
        elif not source.is_file():
            raise ValueError(f'expected build input file: {source}')
        sources.append((source, target, item['kind'], item.get('packages') if item['kind'] == 'go-source' else item.get('files')))
    with tempfile.TemporaryDirectory(prefix='.stage-', dir=recipe) as temporary:
        staged = Path(temporary)
        for source, target, kind, files in sources:
            destination = staged / target
            destination.parent.mkdir(parents=True, exist_ok=True)
            if kind == 'go-source':
                helper = source / 'scripts/stage-go-source.py'
                spec = importlib.util.spec_from_file_location('stage_go_source', helper)
                module = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(module)
                module.stage(source, destination, files)
            elif kind == 'directory':
                if files:
                    destination.mkdir()
                    for name in files:
                        shutil.copy2(source / name, destination / name)
                else:
                    shutil.copytree(source, destination)
            else:
                shutil.copy2(source, destination)
        destination = recipe / 'inputs'
        if destination.exists():
            shutil.rmtree(destination)
        (staged / 'inputs').rename(destination)


if __name__ == '__main__':
    try:
        stage(Path(sys.argv[1]), os.environ)
    except (OSError, ValueError, KeyError, IndexError, shutil.Error) as error:
        print(f'cannot stage NICo build inputs: {error}', file=sys.stderr)
        sys.exit(1)
