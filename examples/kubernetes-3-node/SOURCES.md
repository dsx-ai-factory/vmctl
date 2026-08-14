# K3s example sources

Versions were reviewed on 2026-08-14. Exact values are centralized in
`versions.env` and duplicated in the immutable image template where required
during Packer builds.

## Ubuntu 26.04 cloud image

- URL: `https://cloud-images.ubuntu.com/releases/resolute/release/ubuntu-26.04-server-cloudimg-amd64.img`
- SHA-256: `9dc7c5363c0146a08ba0c9aa834d82c2c6dfbb1c471ad9a2f0aba1189e21be05`

## K3s

- Version: `v1.36.3+k3s1`
- Binary URL: `https://github.com/k3s-io/k3s/releases/download/v1.36.3%2Bk3s1/k3s`
- Binary SHA-256: `2f98a9f8fe5782479ee2d54e70a1b10a7f6fd4cae8d38ed3098452dc6eed76b5`
- Installer URL: `https://raw.githubusercontent.com/k3s-io/k3s/v1.36.3%2Bk3s1/install.sh`
- Installer SHA-256: `46177d4c99440b4c0311b67233823a8e8a2fc09693f6c89af1a7161e152fbfad`
- Documentation: `https://docs.k3s.io/quick-start`

The image verifies and installs both artifacts. At runtime the official
installer is run with `INSTALL_K3S_SKIP_DOWNLOAD=true`, so its only job is to
create the appropriate server or agent systemd service around the verified
binary.
