#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import contextlib
import errno
import importlib.util
import io
from pathlib import Path
import tempfile
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("sf_guest", Path(__file__).with_name("sf-guest.py"))
guest = importlib.util.module_from_spec(spec)
spec.loader.exec_module(guest)


class DiscoveryTests(unittest.TestCase):
    def test_detaching_device_can_return_enodev_before_sysfs_removal(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "mlx5_core.sf.1").mkdir()
            live = root / "mlx5_core.sf.2"
            live.mkdir()
            (live / "sfnum").write_text("7\n")
            read_text = Path.read_text

            def read_sfnum(path, *args, **kwargs):
                if path.parent.name == "mlx5_core.sf.1":
                    raise OSError(errno.ENODEV, "No such device")
                return read_text(path, *args, **kwargs)

            warnings = io.StringIO()
            with mock.patch.object(Path, "read_text", read_sfnum), contextlib.redirect_stderr(warnings):
                self.assertEqual(guest.sf_aux(7, root), live)
                self.assertIsNone(guest.sf_aux(1, root))
            self.assertIn("warning: SF disappeared during discovery:", warnings.getvalue())

    def test_other_sysfs_errors_are_not_treated_as_detachment(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "mlx5_core.sf.1").mkdir()
            with mock.patch.object(Path, "read_text", side_effect=OSError(errno.EIO, "I/O error")):
                with self.assertRaises(OSError) as caught:
                    guest.sf_aux(1, root)
                self.assertEqual(caught.exception.errno, errno.EIO)

    def test_auxiliary_removal_during_enumeration_does_not_abort_wait(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "mlx5_core.sf.1").symlink_to(root / "removed")
            live = root / "mlx5_core.sf.2"
            live.mkdir()
            (live / "sfnum").write_text("7\n")
            warnings = io.StringIO()
            with contextlib.redirect_stderr(warnings):
                self.assertEqual(guest.sf_aux(7, root), live)
                self.assertIsNone(guest.sf_aux(1, root))
            self.assertIn("warning: SF disappeared during discovery:", warnings.getvalue())


if __name__ == "__main__":
    unittest.main()
