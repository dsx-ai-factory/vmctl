<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Build and serve core documentation

Core documentation builds independently with Sphinx. It needs Python 3.11+,
uv, and just; no sibling checkout, Node.js, Fern account, or daemon is required.

From the repository root:

```sh
just sphinx-deps
just sphinx-build
just sphinx-serve
```

Open http://127.0.0.1:8000/. Supply another port with `just sphinx-serve 8001`.
The server binds to loopback. Rebuild after editing and refresh the browser.
The static files in `build/docs/html/` can be served by any static web server.

## Content ownership

Edit ordinary Markdown in `docs/user/` and the existing reference pages.
`docs/docs.toml` declares the page hierarchy. The assembler copies declared
pages, keeps links between published pages local, and points other source links
at the repository. It also copies referenced images and validates the rendered
links and heading anchors. Run `just sphinx-test` for assembly tests.

`docs/site/` owns the core homepage, theme, and single-component registry.
All generated output and the Python environment live under `build/docs/`.
The dependency versions are recorded in `docs/uv.lock`.

The separate combined documentation repository owns cross-repo assembly,
Library and Examples tabs, and Fern configuration. It can consume core's same
Markdown and `docs/docs.toml`; core has no dependency on it.
