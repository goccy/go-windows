// Command gowindows runs 64-bit Windows programs, for arm64 and x64, without
// Windows.
//
//	gowindows run [flags] PROGRAM [ARG...]
//	GOOS=windows go test -exec "gowindows run -dir $PWD" ./...
//	gowindows version
//
// PROGRAM is a program of this computer (app.exe), or one of the machine's
// (cmd). It has this process's standard input, output and error, and its exit
// code is this process's.
//
// The program sees the files below -dir, by default the working directory, and
// nothing else of this computer: no network unless -allow names what it may
// reach. They are on drive W: under the paths they have here, so that
// /home/me/app is W:\home\me\app, and /home/me/app too, for W: is the current
// drive. Its working directory is this process's.
package main

import (
	"context"
	"debug/pe"
	"errors"
	"flag"
	"fmt"
	"io"
	stdnet "net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/goccy/go-linux/net"

	windows "github.com/goccy/go-windows"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "run":
		os.Exit(run(os.Args[2:]))
	case "version":
		os.Exit(printVersion())
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  gowindows run [flags] PROGRAM [ARG...]   run a Windows program (gowindows run -h for the flags)
  gowindows version                        print gowindows' version`)
	os.Exit(2)
}

// list is a flag that may be given several times.
type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

// closing closes c as the command ends, and tells a failure on standard error.
func closing(c io.Closer) {
	if err := c.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "gowindows:", err)
	}
}

// failed is the exit code of a program that could not be run, as docker's.
const failed = 125

// stopGrace is how long a program gets to end after it was asked to.
const stopGrace = 10 * time.Second

// hostHasBasicBlockJIT is whether BasicBlockJIT takes effect on this host.
// Elsewhere the machine's code is interpreted.
const hostHasBasicBlockJIT = (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")

func run(args []string) int {
	flags := flag.NewFlagSet("gowindows run", flag.ExitOnError)
	var publish, volumes, env, allow list
	flags.Var(&publish, "p", "publish a port: [HOST:]HOSTPORT:PORT[/udp], on 127.0.0.1 unless HOST is given (repeatable)")
	flags.Var(&volumes, "v", `mount a directory: HOSTDIR:PATH[:ro], where PATH is a drive (D:) or a directory (C:\data) (repeatable)`)
	flags.Var(&env, "e", "set an environment variable: KEY=VALUE (repeatable)")
	flags.Var(&allow, "allow", "let the program reach a host: NAME[:PORT], or * for every host (repeatable; default: no network)")
	shared := flags.String("dir", ".", "the directory whose files the program sees, on drive W:")
	workdir := flags.String("w", "", `working directory, a Windows path (default: this one, or C:\ if it is not below -dir)`)
	memory := flags.Uint64("m", windows.DefaultMemoryBytes>>20, "memory of the machine in MiB")
	jit := flags.String("jit", "basicblock", "how the program's code is compiled to native code: basicblock (on amd64 and arm64 Linux and macOS hosts), region (on arm64 ones) or none; it is interpreted with none and on other hosts")
	arch := flags.String("arch", "", "processor of the machine: arm64, which runs programs for arm64 and x64, or amd64, for x64 only (default: amd64 for an x64 PROGRAM of this computer where basicblock compiles it, otherwise arm64)")
	cpus := flags.Float64("cpus", 1, "how much of a processor the program may use, up to 1")
	terminal := flags.Bool("t", false, "run the program on a console, for one that is used by hand")
	flags.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: gowindows run [flags] PROGRAM [ARG...]")
		flags.PrintDefaults()
	}
	flags.Parse(args) //nolint:errcheck // flag.ExitOnError: Parse exits on an error
	if flags.NArg() == 0 {
		flags.Usage()
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "gowindows:", err)
		return failed
	}

	config := windows.Config{
		Process: windows.ProcessConfig{Env: env, WorkDir: *workdir},
		Limits:  windows.Limits{MemoryBytes: *memory << 20, CPUs: *cpus},
	}
	switch *jit {
	case "none":
	case "basicblock":
		config.CPU.JIT = windows.BasicBlockJIT
	case "region":
		config.CPU.JIT = windows.RegionJIT
	default:
		return fail(fmt.Errorf("-jit %s: not one of none, basicblock, region", *jit))
	}
	switch a := windows.Architecture(*arch); a {
	case "", windows.ARM64, windows.AMD64:
		config.Architecture = a
	default:
		return fail(fmt.Errorf("-arch %s: not one of arm64, amd64", *arch))
	}
	for _, spec := range allow {
		rule, err := allowRule(spec)
		if err != nil {
			return fail(err)
		}
		config.Network.Allow = append(config.Network.Allow, rule)
	}
	mount := func(host, path string, readOnly bool) error {
		dir, err := windows.OpenHostDir(host)
		if err != nil {
			return err
		}
		config.Mounts = append(config.Mounts, windows.Mount{Path: path, FS: dir, ReadOnly: readOnly})
		return nil
	}
	defer func() {
		for _, m := range config.Mounts {
			closing(m.FS.(*windows.HostDir))
		}
	}()
	files, err := locate(*shared, flags.Arg(0))
	if err != nil {
		return fail(err)
	}
	// Only BasicBlockJIT translates x64 code: without it FEX, on the arm64
	// machine, is the faster one.
	if *arch == "" && config.CPU.JIT == windows.BasicBlockJIT && hostHasBasicBlockJIT && isX64(files.file) {
		config.Architecture = windows.AMD64
	}
	if err := mount(files.shared, drivePath(files.shared), false); err != nil {
		return fail(err)
	}
	if files.programDir != "" {
		if err := mount(files.programDir, drivePath(files.programDir), true); err != nil {
			return fail(err)
		}
	}
	if *workdir == "" {
		config.Process.WorkDir = files.workDir
	}
	for _, spec := range volumes {
		v, err := parseVolume(spec)
		if err != nil {
			return fail(err)
		}
		if err := mount(v.host, v.guest, v.readOnly); err != nil {
			return fail(err)
		}
	}
	var ports []port
	for _, spec := range publish {
		p, err := parsePort(spec)
		if err != nil {
			return fail(err)
		}
		ports = append(ports, p)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	m, err := windows.New(config)
	if err != nil {
		return fail(err)
	}
	defer closing(m)
	var publishing []*windows.PublishedPort
	for _, p := range ports {
		published, err := m.Publish(p.network, p.host, p.guest)
		if err != nil {
			return fail(err)
		}
		publishing = append(publishing, published)
		fmt.Fprintf(os.Stderr, "gowindows: %s %s -> %s\n", p.network, published.Addr(), p.guest)
	}

	program := m.Command(files.program, flags.Args()[1:]...)
	program.Stdin, program.Stdout, program.Stderr = os.Stdin, os.Stdout, os.Stderr
	followsWindow := false
	if *terminal {
		program.Terminal = &windows.Terminal{Term: os.Getenv("TERM")}
		stdin := int(os.Stdin.Fd())
		if rows, cols, ok := terminalSize(stdin); ok {
			program.Terminal.Rows, program.Terminal.Cols = rows, cols
		}
		// This side's terminal passes every key on as it is: the program's
		// console is the one that gives the keys their meaning.
		if restore, err := rawTerminal(stdin); err == nil {
			defer restore()
			followsWindow = true
		}
	}
	if err := program.Start(ctx); err != nil {
		return fail(err)
	}
	if followsWindow {
		stdin := int(os.Stdin.Fd())
		resize := func() {
			if rows, cols, ok := terminalSize(stdin); ok {
				// A program that has ended has no size to take: its
				// end is Wait's to tell.
				program.Resize(rows, cols) //nolint:errcheck // see above
			}
		}
		// The size is given once more after the handler is in place, for a
		// change during the start.
		onResize(resize)
		resize()
	}
	ended := make(chan error, 1)
	go func() { ended <- program.Wait() }()
	select {
	case err = <-ended:
	case <-ctx.Done():
		// A second signal ends this process at once.
		stop()
		grace, cancel := context.WithTimeout(context.Background(), stopGrace)
		// Stop's result is the program's end, which ended gives.
		go program.Stop(grace) //nolint:errcheck // see above
		err = <-ended
		cancel()
	}
	stop()
	// What the program sent through a published port reaches its client before
	// the machine closes.
	finish, cancel := context.WithTimeout(context.Background(), stopGrace)
	defer cancel()
	for _, published := range publishing {
		if err := published.Shutdown(finish); err != nil {
			fmt.Fprintf(os.Stderr, "gowindows: the published port %s: %v\n", published.Addr(), err)
		}
	}
	var exit *windows.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit) && exit.Signal() != 0:
		return 128 + int(exit.Signal())
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	return fail(err)
}

// files is where the program and its files are.
type files struct {
	// shared is the host's directory the program sees, and programDir the
	// one of the program's own file, if it is not below shared.
	shared, programDir string
	// file is the program's file on the host, empty for a program of the
	// machine's.
	file string
	// program and workDir are the program and its working directory as the
	// machine has them.
	program, workDir string
}

// locate finds the files of a program: a file of this computer, or else a name
// or path of the machine's.
func locate(shared, program string) (files, error) {
	// What is below shared is told by the names without symbolic links, for
	// none leads the program out of the directory. The program sees it under
	// the name it was given by, which the arguments may have.
	named, err := filepath.Abs(shared)
	if err != nil {
		return files{}, err
	}
	shared, err = filepath.EvalSymlinks(named)
	if err != nil {
		return files{}, err
	}
	inShared := func(path string) (string, bool) {
		rel, err := filepath.Rel(shared, path)
		return drivePath(filepath.Join(named, rel)), err == nil && filepath.IsLocal(rel)
	}
	real := func(path string) (string, error) {
		path, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(path)
	}
	f := files{shared: named, program: program}
	cwd, err := real(".")
	if err != nil {
		return files{}, err
	}
	if dir, ok := inShared(cwd); ok {
		f.workDir = dir
	}
	// What is no file here is the machine's to find.
	if info, statErr := os.Stat(program); statErr != nil || !info.Mode().IsRegular() {
		return f, nil //nolint:nilerr // see above
	}
	path, err := real(program)
	if err != nil {
		return files{}, err
	}
	f.file = path
	if in, ok := inShared(path); ok {
		f.program = in
	} else {
		f.program, f.programDir = drivePath(path), filepath.Dir(path)
	}
	return f, nil
}

// isX64 reports whether a file is a program for x64. What cannot be read as a
// program (a batch file, say) is none.
func isX64(file string) bool {
	program, err := pe.Open(file)
	if err != nil {
		return false
	}
	defer program.Close() //nolint:errcheck // it was only read
	return program.Machine == pe.IMAGE_FILE_MACHINE_AMD64
}

// drivePath is the path on drive W: of an absolute path of the host. A drive of
// a Windows host is a directory there.
func drivePath(path string) string {
	volume := filepath.VolumeName(path)
	rest := strings.TrimPrefix(filepath.ToSlash(path[len(volume):]), "/")
	drive := strings.Trim(strings.ReplaceAll(volume, ":", ""), `\/`)
	return `W:\` + strings.ReplaceAll(strings.TrimPrefix(drive+"/"+rest, "/"), "/", `\`)
}

// port is a port to publish.
type port struct {
	network, host, guest string
}

// parsePort reads [HOST:]HOSTPORT:PORT[/udp].
func parsePort(spec string) (port, error) {
	bad := fmt.Errorf("-p %s: want [HOST:]HOSTPORT:PORT[/udp]", spec)
	p := port{network: "tcp"}
	rest, network, hasNetwork := strings.Cut(spec, "/")
	if hasNetwork {
		if network != "tcp" && network != "udp" {
			return p, bad
		}
		p.network = network
	}
	// The machine's port is the last part, the host's port the one before;
	// what is before that is the host's address, which may have colons of its
	// own in brackets.
	last := strings.LastIndexByte(rest, ':')
	if last < 0 {
		return p, bad
	}
	guestPort, hostPart := rest[last+1:], rest[:last]
	host, hostPort := "127.0.0.1", hostPart
	if i := strings.LastIndexByte(hostPart, ':'); i >= 0 {
		host, hostPort = strings.Trim(hostPart[:i], "[]"), hostPart[i+1:]
	}
	for _, number := range []string{guestPort, hostPort} {
		if n, err := strconv.Atoi(number); err != nil || n < 0 || n > 65535 {
			return p, bad
		}
	}
	if host == "" || guestPort == "0" {
		return p, bad
	}
	p.host = stdnet.JoinHostPort(host, hostPort)
	p.guest = stdnet.JoinHostPort("127.0.0.1", guestPort)
	return p, nil
}

// volume is a host directory to mount.
type volume struct {
	host, guest string
	readOnly    bool
}

// parseVolume reads HOSTDIR:PATH[:ro], where PATH begins with a drive.
func parseVolume(spec string) (volume, error) {
	rest, readOnly := strings.CutSuffix(spec, ":ro")
	drive := strings.LastIndexByte(rest, ':')
	if drive < 3 || rest[drive-2] != ':' {
		return volume{}, fmt.Errorf(`-v %s: want HOSTDIR:PATH[:ro], where PATH is a drive (D:) or a directory (C:\data)`, spec)
	}
	return volume{host: rest[:drive-2], guest: rest[drive-1:], readOnly: readOnly}, nil
}

// allowRule reads NAME[:PORT] or *.
func allowRule(spec string) (*net.AllowPolicy, error) {
	if spec == "*" {
		return net.AllowAll(), nil
	}
	bad := fmt.Errorf("-allow %s: want NAME[:PORT] or *", spec)
	host, port, hasPort := strings.Cut(spec, ":")
	if host == "" {
		return nil, bad
	}
	rule := net.Allow(host)
	if hasPort {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, bad
		}
		rule = rule.Port(n)
	}
	return rule, nil
}
