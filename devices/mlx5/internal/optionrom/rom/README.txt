Generated ARM64 iPXE driver-only PCI option ROM.

Run devices/mlx5/cmd/mlx5-device-uefi/build-rom.sh from the repository root to build 15b3a2dc.efirom from the pinned upstream source.
The ROM is generated rather than stored in Git. Its GPL license, corresponding
source revision, source archive and build command are recorded by the script.
This directory is embedded into the device package; no guest disk or change
to the system UEFI image is needed.
