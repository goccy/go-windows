# Third-party software

Every program built with go-windows, `gowindows` among them, carries the software
below, under its own licenses. The code of this repository is MIT licensed
([LICENSE](LICENSE)). The versions are those in [go.mod](go.mod), and the notices
and license texts in [licenses](licenses) are of these versions.

## The kernel

[go-linux](https://github.com/goccy/go-linux) (MIT) runs a Linux kernel and its
initramfs translated to Go, the module
[linuxwasm2go](https://github.com/goccy/linuxwasm2go): GPL-2.0-only as a whole.

What it holds, the license texts and where its complete source is:
[licenses/go-linux/THIRD-PARTY.md](licenses/go-linux/THIRD-PARTY.md).

## Wine

[go-wine-bundle](https://github.com/goccy/go-wine-bundle) (MIT) embeds the images
of [wine-image](https://github.com/goccy/wine-image): Wine (LGPL-2.1-or-later),
FEX (MIT, in the arm64 image) and packages of Debian under their own licenses.

- What they hold and where its source is:
  [licenses/wine-image/THIRD-PARTY.md](licenses/wine-image/THIRD-PARTY.md).
- License texts: Wine's in [licenses/wine](licenses/wine), and all of them in each
  image, in `Z:\usr\share\licenses` for a Windows program:
  `gowindows run cmd /c dir /s Z:\usr\share\licenses` lists them.
- Source: `sources-arm64.tar` and `sources-amd64.tar` of
  [wine-image's release](https://github.com/goccy/wine-image/releases) of that
  version.

## Go

`github.com/klauspost/compress` (BSD-3-Clause, and others for parts of it:
[licenses/compress/LICENSE](licenses/compress/LICENSE)), and the Go runtime and
standard library (BSD-3-Clause:
[licenses/go-linux/licenses/go/LICENSE](licenses/go-linux/licenses/go/LICENSE)).
