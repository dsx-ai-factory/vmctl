#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Assemble declared Markdown pages; build core documentation without fetching or executing component code."""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import shutil
import sys
import tomllib
from pathlib import Path
from urllib.parse import quote, unquote, urlsplit

from markdown_it import MarkdownIt

ROOT = Path(__file__).resolve().parents[2]
SLUG = re.compile(r"[a-z][a-z0-9-]*\Z")
IMAGE_SUFFIXES = {".png", ".svg", ".jpg", ".jpeg", ".gif", ".webp", ".ico"}


def read_toml(path: Path) -> dict:
    with path.open("rb") as stream:
        return tomllib.load(stream)


def contained(root: Path, value: str) -> Path:
    if not isinstance(value, str) or not value or Path(value).is_absolute():
        raise ValueError(f"expected a nonempty relative path, got {value!r}")
    path = (root / value).resolve()
    if not path.is_relative_to(root.resolve()):
        raise ValueError(f"path escapes repository {root}: {value}")
    return path


def title(value: object) -> str:
    if not isinstance(value, str) or not value.strip() or any(c in value for c in "\n\r<>[]"):
        raise ValueError(f"invalid navigation title: {value!r}")
    return value


def validate_manifest(root: Path, manifest: dict) -> list[Path]:
    if set(manifest) != {"version", "title", "source_url", "nav"} or manifest["version"] != 1:
        raise ValueError("manifest requires version=1, title, source_url, and nav only")
    title(manifest["title"])
    url = urlsplit(manifest["source_url"])
    if url.scheme != "https" or not url.netloc or url.query or url.fragment:
        raise ValueError("source_url must be an HTTPS source-browser URL without query or fragment")
    pages = []

    def walk(nodes):
        if not isinstance(nodes, list) or not nodes:
            raise ValueError("nav and children must be nonempty arrays")
        for node in nodes:
            if not isinstance(node, dict):
                raise ValueError("navigation entries must be tables")
            title(node.get("title"))
            if set(node) == {"title", "path"}:
                path = contained(root, node["path"])
                if path.suffix != ".md" or not path.is_file():
                    raise ValueError(f"missing Markdown page: {path}")
                if path in pages:
                    raise ValueError(f"page declared twice: {path}")
                if path.relative_to(root).parts[0] in {"index.md", "_navigation"}:
                    raise ValueError(f"reserved component path: {path}")
                pages.append(path)
            elif set(node) == {"title", "children"}:
                walk(node["children"])
            else:
                raise ValueError("each entry requires title and exactly one of path or children")
    walk(manifest["nav"])
    return pages


def rewrite_markdown(text: str, source: Path, root: Path, published: set[Path],
                     output: Path, source_url: str) -> str:
    """Keep published links relative; send other links to the source browser.

    Use the Markdown parser to find real destinations, excluding code. Modify
    only the prose lines containing those tokens; leave code samples untouched.
    """
    parser = MarkdownIt("commonmark")
    env = {}
    tokens = parser.parse(text, env)
    lines = text.splitlines(keepends=True)

    def resolve(url: str, image: bool = False, html: bool = False) -> str:
        parsed = urlsplit(url)
        if parsed.scheme or parsed.netloc or not parsed.path:
            return url
        if parsed.path.startswith("/"):
            raise ValueError(f"use repository-relative links in {source}: {url}")
        target = contained(root, str(source.parent.relative_to(root) / unquote(parsed.path)))
        suffix = ("?" + parsed.query if parsed.query else "") + ("#" + parsed.fragment if parsed.fragment else "")
        if target in published:
            return str(Path(parsed.path).with_suffix(".html")) + suffix if html else url
        if image or target.suffix.lower() in IMAGE_SUFFIXES:
            if not target.is_file():
                raise ValueError(f"missing image in {source}: {url}")
            dest = output / target.relative_to(root)
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(target, dest)
            return url
        return source_url.rstrip("/") + "/" + quote(target.relative_to(root).as_posix(), safe="/") + suffix

    def rewrite_chunk(chunk, destinations):
        # Protect inline code spans, including code containing Markdown-looking links.
        parts = re.split(r"(`+[^`]*`+)", chunk)
        for index in range(0, len(parts), 2):
            for old, image in destinations:
                new = resolve(old, image)
                if new == old:
                    continue
                pattern = r"(\]\(<?)" + re.escape(old) + r"(?=>?(?:\s|\)))"
                parts[index] = re.sub(pattern, lambda m: m.group(1) + new, parts[index])
        return "".join(parts)

    for token in reversed(tokens):
        if token.type == "inline" and token.map:
            destinations = []
            for child in token.children or []:
                if child.type == "link_open":
                    destinations.append((child.attrGet("href"), False))
                elif child.type == "image":
                    destinations.append((child.attrGet("src"), True))
            start, end = token.map
            lines[start:end] = [rewrite_chunk("".join(lines[start:end]), destinations)] + [""] * (end - start - 1)
    # Reference-style links are tracked by the parser, so code blocks are excluded.
    for ref in env.get("references", {}).values():
        start, end = ref["map"]
        old = ref["href"]
        new = resolve(old)
        lines[start:end] = ["".join(lines[start:end]).replace(old, new, 1)] + [""] * (end - start - 1)
    # HTML images/links: restrict edits to actual HTML tokens, not code blocks.
    for token in reversed(tokens):
        if token.map and (token.type == "html_block" or
                          (token.type == "inline" and any(c.type == "html_inline" for c in token.children or []))):
            start, end = token.map
            chunk = "".join(lines[start:end])
            chunk = re.sub(r'(<[^>]*?\b(src|href)=[\"\x27])([^\"\x27]+)([\"\x27])',
                           lambda m: m[1] + resolve(m[3], m[2] == "src", html=True) + m[4], chunk)
            lines[start:end] = [chunk] + [""] * (end - start - 1)
    return "".join(lines)


def write_page(path: Path, text: str):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


def toctree(entries: list[str]) -> str:
    return "\n```{toctree}\n:maxdepth: 3\n\n" + "\n".join(entries) + "\n```\n"


def assemble(registry: Path, destination: Path, site: Path, overrides: dict[str, Path]):
    registry = registry.resolve()
    config = read_toml(registry)
    if set(config) != {"version", "components"} or config["version"] != 1:
        raise ValueError("registry requires version=1 and components")
    components = []
    ids = set()
    for component in config["components"]:
        if set(component) != {"id", "path", "manifest"}:
            raise ValueError("components require id, path, and manifest")
        name = component["id"]
        if not isinstance(name, str) or not SLUG.fullmatch(name) or name in ids:
            raise ValueError(f"invalid or duplicate component id: {name!r}")
        ids.add(name)
        root = overrides.get(name, registry.parent / component["path"]).resolve()
        manifest_path = contained(root, component["manifest"])
        manifest = read_toml(manifest_path)
        pages = validate_manifest(root, manifest)
        components.append((name, root, manifest_path, manifest, pages))
    if overrides.keys() - ids:
        raise ValueError(f"unknown component overrides: {sorted(overrides.keys() - ids)}")
    # Validation finishes before replacing any previous generated output.
    if destination.exists():
        shutil.rmtree(destination)
    shutil.copytree(site, destination)
    component_entries = []
    inventory = []
    sidebar = []
    for name, root, manifest_path, manifest, pages in components:
        output = destination / "components" / name
        component_entries.append(f'{manifest["title"]} <{name}/index>')
        for source in pages:
            content = rewrite_markdown(source.read_text(encoding="utf-8"), source, root,
                                       set(pages), output, manifest["source_url"])
            write_page(output / source.relative_to(root), content)
        def sidebar_nodes(nodes):
            result = []
            for node in nodes:
                entry = {"title": node["title"]}
                if "path" in node:
                    path = contained(root, node["path"]).relative_to(root).with_suffix("").as_posix()
                    entry["doc"] = f"components/{name}/{path}"
                else:
                    entry["children"] = sidebar_nodes(node["children"])
                result.append(entry)
            return result
        sidebar.append({"title": manifest["title"], "nodes": sidebar_nodes(manifest["nav"])})
        counter = 0
        def navigation(nodes):
            nonlocal counter
            entries = []
            for node in nodes:
                if "path" in node:
                    doc = contained(root, node["path"]).relative_to(root).with_suffix("").as_posix()
                else:
                    counter += 1
                    doc = f"_navigation/{counter}"
                    children = navigation(node["children"])
                    write_page(output / (doc + ".md"), "# " + node["title"] + "\n" + toctree(children))
                entries.append(f'{node["title"]} </components/{name}/{doc}>')
            return entries
        write_page(output / "index.md", "# " + manifest["title"] + "\n" + toctree(navigation(manifest["nav"])))
        inventory.append({"id": name, "manifest_sha256": hashlib.sha256(manifest_path.read_bytes()).hexdigest(),
                          "pages": {p.relative_to(root).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest() for p in pages}})
    write_page(destination / "components/index.md", "# Documentation\n\nChoose a component below.\n" + toctree(component_entries))
    write_page(destination / "_navigation.json", json.dumps(sidebar, indent=2) + "\n")
    write_page(destination.parent / "sources.json", json.dumps(inventory, indent=2) + "\n")
    return sum(len(c[4]) for c in components)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--component", action="append", default=[], metavar="ID=PATH",
                        help="override a local checkout path; no clone or fetch is performed")
    args = parser.parse_args()
    overrides = {}
    try:
        for value in args.component:
            name, path = value.split("=", 1)
            if name in overrides or not path:
                raise ValueError(f"invalid component override: {value}")
            overrides[name] = Path(path).expanduser().resolve()
        count = assemble(ROOT / "docs/site/components.toml", ROOT / "build/docs/source", ROOT / "docs/site", overrides)
    except (ValueError, OSError) as error:
        print(f"Documentation assembly failed: {error}", file=sys.stderr)
        return 1
    print(f"Assembled {count} component pages into {ROOT / '_build/source'}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
