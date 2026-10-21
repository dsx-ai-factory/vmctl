# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import importlib.util
import json
import tempfile
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location("assemble", Path(__file__).parents[1] / "tools/assemble.py")
assemble = importlib.util.module_from_spec(spec)
spec.loader.exec_module(assemble)


class AssemblyTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.repo = self.root / "component"
        self.repo.mkdir()
        (self.repo / "docs").mkdir()
        (self.repo / "README.md").write_text("# Overview\n\n[Guide](docs/guide.md#usage)\n")
        (self.repo / "docs/guide.md").write_text("# Guide\n\n## Usage\n")
        self.manifest = {
            "version": 1, "title": "Core", "source_url": "https://example.org/repo/blob/main",
            "nav": [{"title": "Start", "children": [{"title": "Overview", "path": "README.md"},
                                                       {"title": "Guide", "path": "docs/guide.md"}]}],
        }

    def test_missing_page_rejected(self):
        self.manifest["nav"][0]["children"][0]["path"] = "absent.md"
        with self.assertRaisesRegex(ValueError, "missing Markdown"):
            assemble.validate_manifest(self.repo, self.manifest)

    def test_duplicate_page_rejected(self):
        self.manifest["nav"][0]["children"].append({"title": "Again", "path": "README.md"})
        with self.assertRaisesRegex(ValueError, "declared twice"):
            assemble.validate_manifest(self.repo, self.manifest)

    def test_escape_and_symlink_rejected(self):
        outside = self.root / "private.md"
        outside.write_text("private")
        (self.repo / "escape.md").symlink_to(outside)
        for path in ["../private.md", "escape.md", str(outside)]:
            with self.subTest(path=path), self.assertRaises(ValueError):
                assemble.contained(self.repo, path)

    def test_invalid_node_rejected(self):
        self.manifest["nav"][0]["extra"] = "typo"
        with self.assertRaisesRegex(ValueError, "exactly one"):
            assemble.validate_manifest(self.repo, self.manifest)

    def test_links_assets_and_code(self):
        (self.repo / "docs/logo.svg").write_text('<svg xmlns="http://www.w3.org/2000/svg"/>')
        text = '''# Test

[Guide](docs/guide.md#usage)
[Code](src/main.go)
![Logo](docs/logo.svg)
[Source][src]

[src]: src/main.go

`[Code](src/main.go)`

```sh
[Code](src/main.go)
```

<img src="docs/logo.svg">
<a href="docs/guide.md#usage">Guide</a>
'''
        output = self.root / "output"
        result = assemble.rewrite_markdown(text, self.repo / "README.md", self.repo,
                                          {self.repo / "docs/guide.md"}, output,
                                          self.manifest["source_url"])
        self.assertIn("[Guide](docs/guide.md#usage)", result)
        self.assertIn("[Code](https://example.org/repo/blob/main/src/main.go)", result)
        self.assertIn("[src]: https://example.org/repo/blob/main/src/main.go", result)
        self.assertIn('<a href="docs/guide.html#usage">Guide</a>', result)
        self.assertIn("`[Code](src/main.go)`", result)
        self.assertIn("```sh\n[Code](src/main.go)\n```", result)
        self.assertEqual((output / "docs/logo.svg").read_bytes(), (self.repo / "docs/logo.svg").read_bytes())

    def test_nested_assembly_preserves_sources_and_removes_stale_pages(self):
        manifest = self.repo / "docs/docs.toml"
        manifest.write_text('''version = 1
title = "Core"
source_url = "https://example.org/repo/blob/main"
nav = [{title = "Start", children = [{title = "Overview", path = "README.md"}, {title = "Guide", path = "docs/guide.md"}]}]
''')
        registry = self.root / "components.toml"
        registry.write_text('''version = 1
[[components]]
id = "core"
path = "component"
manifest = "docs/docs.toml"
''')
        site = self.root / "site"
        site.mkdir()
        (site / "index.md").write_text("# Home\n")
        output = self.root / "build/source"
        before = {p: p.read_bytes() for p in self.repo.rglob("*") if p.is_file()}
        self.assertEqual(assemble.assemble(registry, output, site, {}), 2)
        self.assertIn("Overview </components/core/README>",
                      (output / "components/core/_navigation/1.md").read_text())
        (output / "stale.md").write_text("stale")
        assemble.assemble(registry, output, site, {})
        self.assertFalse((output / "stale.md").exists())
        self.assertTrue((output.parent / "sources.json").is_file())
        sidebar = json.loads((output / "_navigation.json").read_text())
        self.assertEqual(sidebar[0]["nodes"][0]["children"][1],
                         {"title": "Guide", "doc": "components/core/docs/guide"})
        self.assertEqual(before, {p: p.read_bytes() for p in self.repo.rglob("*") if p.is_file()})
        with self.assertRaisesRegex(ValueError, "unknown component"):
            assemble.assemble(registry, output, site, {"typo": self.repo})
        registry.write_text(registry.read_text() + '\n[[components]]\nid = "core"\npath = "component"\nmanifest = "docs/docs.toml"\n')
        with self.assertRaisesRegex(ValueError, "duplicate component"):
            assemble.assemble(registry, output, site, {})


if __name__ == "__main__":
    unittest.main()
