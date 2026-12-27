# go-windows

Runs 64-bit Windows programs, for arm64 and x64, inside a Go process: no
Windows, no Wine or Docker to install, no root, no cgo.

The programs run in [Wine](https://www.winehq.org), embedded by
[go-wine-bundle](https://github.com/goccy/go-wine-bundle), on the Linux kernel
of [go-linux](https://github.com/goccy/go-linux), translated to Go. They see
nothing of the host but what the `Config` gives them.

## Tests for Windows, without Windows

```console
$ go install github.com/goccy/go-windows/cmd/gowindows@latest
$ GOOS=windows go test -exec "gowindows run -dir $PWD" ./...
```

`-dir` is what the tests see of the computer: here the module, so that they find
their `testdata`. `GOARCH` may be `arm64` or `amd64`. For tests that compute
much, `-jit basicblock` compiles their code to native code (amd64 and arm64
Linux and macOS hosts).

With `-cover`, set `GOTMPDIR` to a directory below `-dir`: the tests write their
coverage there.

What passes in Wine is not certain to pass in Windows, nor the other way round.

## The command

```console
$ gowindows run app.exe arg
$ gowindows run -t cmd
$ gowindows run -v ~/data:D: -allow example.com:443 -p 8080:80 app.exe
```

The program has the command's standard input, output and error, and its exit code
is the command's. It sees the files below `-dir`, by default the working
directory, on drive `W:` under the paths they have on the host. A program that is
not below it sees its own directory too, read-only. `gowindows run -h` lists the
flags.

## The machine's processor

Two builds of Wine are embedded, and a machine has one of them, on any host:

| `Config.Architecture`, `-arch` | runs programs for | code for x64 is run by |
|---|---|---|
| `ARM64`, `arm64` (the default) | arm64 and x64 | FEX, an emulator in the machine |
| `AMD64`, `amd64` | x64 | go-linux itself |

With `BasicBlockJIT`, x64 programs that run much code start faster on `AMD64`:
PowerShell 7 took 5.5 seconds instead of 17 (Apple M5). Small ones take about as
long on either. Without it, x64 programs are slower on `AMD64`. So the command
takes `amd64` when it is given an x64 program of the host and `-jit basicblock`,
and `arm64` otherwise. Use `-arch arm64` for an x64 program that starts programs
for arm64, and `-arch amd64` for one that is named by its path in the machine
(`-v ~/tools:T: 'T:\app.exe'`).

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

The first program of a machine takes one to two seconds to start, with Wine; the
next ones a fraction of a second. A `Snapshot` taken after the first program has
run restores a machine that has Wine running already.

## Limits

- 32-bit programs do not run.
- Nothing is shown and no sound is played. Programs can make windows, get their
  messages and draw into bitmaps.
- An exit code has 8 bits: of `0xC0000005`, 5 is told.
- On an `ARM64` machine, an x64 program's standard error begins with a line of
  FEX, which runs it.
- `TEMP` and `TMP` cannot be set.
- A program that is run without a console gets no Ctrl-C. On one (`-t`,
  `Cmd.Terminal`), an Enter or Ctrl-C counts only while the program reads its
  input.

## License

The code of this repository is under the [MIT license](LICENSE). Programs that
import it carry Wine and other software under their own licenses, among them the
LGPL: see
[THIRD-PARTY.md of go-wine-bundle](https://github.com/goccy/go-wine-bundle/blob/main/THIRD-PARTY.md)
and [of go-linux](https://github.com/goccy/go-linux/blob/main/THIRD-PARTY.md).
