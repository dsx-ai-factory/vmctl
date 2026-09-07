# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import pathlib
import sys


def main() -> None:
    if len(sys.argv) != 2:
        raise ValueError("usage: prepare-api-chart.py DEPLOYMENT_TEMPLATE")

    deployment_path = pathlib.Path(sys.argv[1])
    contents = deployment_path.read_text(encoding="utf-8")
    rolling_update = "  strategy:\n    type: RollingUpdate\n"
    recreate = (
        "  strategy:\n"
        "    # The NICo-local control plane cannot reserve a second 8 GiB API pod.\n"
        "    type: Recreate\n"
    )
    count = contents.count(rolling_update)
    if count != 1:
        raise ValueError(
            "upstream NICo API deployment contains "
            f"{count} RollingUpdate strategy blocks; expected exactly one"
        )

    deployment_path.write_text(
        contents.replace(rolling_update, recreate), encoding="utf-8"
    )


if __name__ == "__main__":
    main()
