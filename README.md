# go-windows

[![PkgGoDev](https://pkg.go.dev/badge/github.com/goccy/go-windows)](https://pkg.go.dev/github.com/goccy/go-windows)
[![CI](https://github.com/goccy/go-windows/actions/workflows/ci.yml/badge.svg)](https://github.com/goccy/go-windows/actions/workflows/ci.yml)

Runs 64-bit Windows programs, for arm64 and x64, inside a Go process: no
Windows, no Wine or Docker to install, no root, no cgo.

The programs run in [Wine](https://www.winehq.org), embedded by
[go-wine-bundle](https://github.com/goccy/go-wine-bundle), on the Linux kernel
of [go-linux](https://github.com/goccy/go-linux), translated to Go.

## Features

- **One binary.** Wine and the kernel are in the program that imports the
  package. Nothing is installed, downloaded or unpacked where it runs.
- **Windows tests on Linux and macOS.** `go test -exec` runs the tests of a Go
  module as Windows programs.
- **Closed by default.** A program sees nothing of the host but what the
  `Config` grants: directories as drives, hosts it may reach, ports to publish.
- **The shape of os/exec.** `Machine.Command` returns a `Cmd` with `Run`,
  `Output`, `StdinPipe` and the others.
- **Snapshots.** A machine is saved with Wine running and restored any number of
  times.

It is Wine, not Windows: what passes here is not certain to pass on Windows, nor
the other way round.

## Requirements

A Linux or macOS host, amd64 or arm64, and Go 1.25.12 or later to build. CI tests
Linux on both and macOS on arm64. The package builds on other systems too, but is
not tested there, and has no JIT.

A machine has 1 GiB of memory by default, which the host commits as it is used. A
binary with the package is about 210 MB.

## The command

Each [release](https://github.com/goccy/go-windows/releases) has `gowindows` built
for macOS and Linux on amd64 and arm64: archives, and deb, rpm and apk packages for
Linux. GitHub's attestations say that the release workflow built them from the
source of that version, which `gh attestation verify FILE --repo goccy/go-windows`
verifies. Or build it, which takes some minutes:

```console
$ go install github.com/goccy/go-windows/cmd/gowindows@latest
```

```console
$ gowindows run app.exe arg
$ gowindows run -t cmd
$ gowindows run -v ~/data:D: -allow example.com:443 -p 8080:80 app.exe
```

The program has the command's standard input, output and error, and its exit code
is the command's. It sees the files below `-dir`, by default the working
directory, on drive `W:` under the paths they have on the host. A program that is
not below it sees its own directory too, read-only.

The program's code is compiled to native code, for which the command maps
executable memory. `-jit none` interprets it instead, many times slower. In the
package the JIT is off unless `Config.CPU` turns it on.

`gowindows run -h` lists the flags, and `gowindows version` tells the version.

### Tests for Windows

```console
$ GOOS=windows go test -exec "gowindows run -dir $PWD" ./...
```

`-dir` is what the tests see of the computer: here the module, so that they find
their `testdata`. `GOARCH` may be `arm64` or `amd64`. With `-cover`, set
`GOTMPDIR` to a directory below `-dir`: the tests write their coverage there.

In GitHub Actions, on a Linux runner:

```yaml
jobs:
  test-windows:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
      - run: go install github.com/goccy/go-windows/cmd/gowindows@latest
      - run: go test -exec "gowindows run -dir $PWD" ./...
        env:
          GOOS: windows
```

## The package

```go
package main

import (
	"context"
	"log"
	"os"

	windows "github.com/goccy/go-windows"
)

func main() {
	dir, err := windows.OpenHostDir(".")
	if err != nil {
		log.Fatal(err)
	}
	defer dir.Close()
	m, err := windows.New(windows.Config{
		Mounts: []windows.Mount{{Path: `W:\`, FS: dir}},
		CPU:    windows.CPUConfig{JIT: windows.BasicBlockJIT},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer m.Close()

	cmd := m.Command("cmd", "/c", "dir")
	cmd.Dir = `W:\`
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
```

The API is that of go-linux: `Config`, `Mount`, `NetworkConfig`, `Cmd`, `FS`,
`Publish`, `Snapshot` and `Restore` work as there, with Windows paths. What it
does not have is

- the choice of an image and what belongs to it (`Entrypoint`, health checks):
  the image is always an embedded Wine;
- the choice of a user: the programs run as the one the `C:` drive belongs to;
- more than one processor: threads that take turns on one are what gives x64
  programs the memory order they expect. Several machines run at once on several
  processors of the host;
- `Programs`, Go functions as programs of the guest: a Windows program cannot
  wait for the end of one.

## The machine's processor

Two builds of Wine are embedded, and a machine has one of them, on any host:

| `Config.Architecture`, `-arch` | runs programs for | code for x64 is run by |
|---|---|---|
| `ARM64`, `arm64` (the default) | arm64 and x64 | FEX, an emulator in the machine |
| `AMD64`, `amd64` | x64 | go-linux itself |

With `BasicBlockJIT`, x64 programs that run much code start faster on `AMD64`.
Without it, x64 programs are slower there. So the command takes `amd64` for an
x64 program of the host, unless its code is interpreted, and `arm64` otherwise.
Use `-arch arm64` for an x64 program that starts programs for arm64, and
`-arch amd64` for one that is named by its path in the machine
(`-v ~/tools:T: 'T:\app.exe'`).

## Speed

Whole `gowindows run` commands with x64 programs, from the start of the machine
to its end, on an Apple M5:

| | `-arch arm64` | `-arch amd64` |
|---|---:|---:|
| `cmd /c ver` | 1.4 s | 1.7 s |
| `git --version` | 1.8 s | 1.8 s |
| Git Bash, ten commands | 5.2 s | 3.4 s |
| PowerShell 7, `-Command 1` | 17.3 s | 5.5 s |

Most of a short command is the start of Wine, which only the first program of a
machine waits for. A `Snapshot` taken after a program has run restores a machine
that has Wine running already.

## Limits

- 32-bit programs do not run.
- The machine has the programs of Wine, such as `cmd`, `reg` and `robocopy`, and
  none of the tools of a CI runner. Mount those that are needed: PowerShell 7,
  Git for Windows, Python and Node.js run from their zip archives.
- Some of Wine's programs are stubs that do nothing and exit with code 0, as if
  they had succeeded: `powershell` (use PowerShell 7, `pwsh.exe`), `icacls`,
  `dism` and `wevtutil` among them.
- Permissions are not enforced: a program writes to and deletes a read-only file,
  and reads one whose access list denies it.
- Git for Windows refuses a repository in a mounted directory for its owner
  ("dubious ownership"). These variables (`-e`, or `Cmd.Env`) allow it:
  `GIT_CONFIG_COUNT=1`, `GIT_CONFIG_KEY_0=safe.directory`, `GIT_CONFIG_VALUE_0=*`.
- Nothing is shown and no sound is played. Programs can make windows, get their
  messages and draw into bitmaps.
- An exit code has 8 bits: of `0xC0000005`, 5 is told.
- On an `ARM64` machine, an x64 program's standard error begins with a line of
  FEX, which runs it.
- `TEMP` and `TMP` cannot be set.
- A program that is run without a terminal gets no Ctrl-C. On one (`-t`,
  `Cmd.Terminal`), an Enter or Ctrl-C counts only while the program reads its
  input.

## The binaries in this repository

`winlaunch/*/winlaunch.exe` start the programs in the machine. They are built
from [cmd/winlaunch](cmd/winlaunch/main.go), and the same source gives the same
bytes on every host. To see that they are what the source gives, as CI does:

```console
$ make generate
$ git status --short   # tells nothing
```

The images of Wine are not in this repository but in go-wine-bundle, which tells
how to verify them.

## License

The code of this repository is under the [MIT license](LICENSE). What a program
built with it carries besides is not:

- the Linux kernel of go-linux, translated to Go, under the GPL-2.0;
- Wine and the libraries it needs, under the LGPL and other licenses.

Running such a program yourself, in CI or on a server, is not distributing it.
**If you give the binary to others**, the conditions of these licenses apply,
which include offering the source, and the GPL-2.0 may bind the rest of the
binary too. [THIRD-PARTY.md](THIRD-PARTY.md) tells what is in it and where the
source is. This section explains and is not legal advice; the license texts
decide.
