#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
from pathlib import Path
import re
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[4]
EXAMPLE = ROOT / 'examples/nico-local'
spec = importlib.util.spec_from_file_location('stage', EXAMPLE / 'stage-build-inputs.py')
stage = importlib.util.module_from_spec(spec)
spec.loader.exec_module(stage)


class BuildContexts(unittest.TestCase):
    def test_all_recipe_uploads_and_scripts_are_inside_context(self):
        recipes = [*ROOT.glob('library/nico/**/Image.pkr.hcl'), *EXAMPLE.glob('**/Image.pkr.hcl')]
        self.assertGreater(len(recipes), 10)
        for recipe in recipes:
            self.assertEqual(recipe.parent.name, 'build', str(recipe))
            text = recipe.read_text()
            self.assertFalse(set(re.findall(r'var\.(\w+)', text)) -
                             set(re.findall(r'variable "(\w+)"', text)), str(recipe))
            for block in re.findall(r'provisioner\s+"(?:file|shell)"\s*\{(.*?)\n  \}', text, re.S):
                if 'direction' in block and 'download' in block:
                    continue
                for expression in re.findall(r'^\s*(?:source|script)\s*=\s*(.+)$', block, re.M):
                    with self.subTest(recipe=recipe, expression=expression):
                        self.assertRegex(expression, r'^"[^"$]+"$')
                        relative = Path(expression.strip('"'))
                        self.assertFalse(relative.is_absolute())
                        self.assertNotIn('..', relative.parts)
                        if relative.parts[0] != 'inputs':
                            self.assertTrue((recipe.parent / relative).exists(), relative)

    def test_architecture_copies_match(self):
        for variant, canonical in [('deps-arm64', 'deps'), ('images-arm64', 'images'),
                                   ('control-plane-arm64', 'control-plane'),
                                   ('control-plane-dpf-arm64', 'control-plane'), ('pxe', 'control-plane')]:
            for file in (ROOT / 'library/nico' / variant / 'build').iterdir():
                if file.name == 'Image.pkr.hcl' or not file.is_file():
                    continue
                with self.subTest(file=file):
                    self.assertEqual(file.read_bytes(), (ROOT / 'library/nico' / canonical / 'build' / file.name).read_bytes())

    def test_changed_payload_replaces_context_and_missing_input_preserves_it(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            recipe = root / 'build'; recipe.mkdir()
            source = root / 'binary'; source.write_bytes(b'old')
            (recipe / 'build-inputs.json').write_text(json.dumps({'payload': {'path': 'inputs/payload', 'kind': 'file'}}))
            env = {'PKR_VAR_payload': str(source)}
            stage.stage(recipe, env)
            self.assertEqual((recipe / 'inputs/payload').read_bytes(), b'old')
            source.write_bytes(b'fixed')
            stage.stage(recipe, env)
            self.assertEqual((recipe / 'inputs/payload').read_bytes(), b'fixed')
            source.unlink()
            with self.assertRaises(ValueError):
                stage.stage(recipe, env)
            self.assertEqual((recipe / 'inputs/payload').read_bytes(), b'fixed')
            self.assertFalse(list(recipe.glob('.stage-*')))


if __name__ == '__main__':
    unittest.main()
