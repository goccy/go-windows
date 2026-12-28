// Package windows runs 64-bit Windows programs, for arm64 and x64, inside the
// Go process: in Wine on a real Linux kernel translated to Go
// (github.com/goccy/go-linux), with nothing of the host visible to them but
// what the Config grants.
//
// The API is go-linux's, without the choice of an image: a machine has the Wine
// for its Config.Architecture, which is embedded in this package. Paths are
// Windows paths.
package windows

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	stdnet "net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	linux "github.com/goccy/go-linux"
	"github.com/goccy/go-wine-bundle/amd64"
	"github.com/goccy/go-wine-bundle/arm64"
)

// Config configures a machine. The zero value is a machine that can do nothing
// outside itself: no host files, no network, and default limits.
//
// Mounts and Network are the only ways a machine reaches outside itself, each
// as far as it is given.
type Config struct {
	// Architecture is the processor of the machine, on any host. The zero
	// value is ARM64.
	Architecture Architecture
	// Mounts are the host file systems the programs see. Without any,
	// the machine has no access to the host's files.
	Mounts []Mount
	// Network is what the machine may reach. Its zero value is no
	// network at all.
	Network NetworkConfig
	// Process is the environment programs run in.
	Process ProcessConfig
	// Limits bounds the machine and its programs.
	Limits Limits
	// CPU is how the machine's processor runs.
	CPU CPUConfig
	// System is how the machine's system is set up when it boots.
	System SystemConfig
}

// ProcessConfig is the environment of the programs Exec and Command run. A Cmd
// may override each of them.
type ProcessConfig struct {
	// Env are KEY=VALUE entries set over the machine's defaults. The host's
	// environment is never passed on. PATH is put before the machine's own,
	// and TEMP and TMP cannot be set.
	// Variables that configure Wine (WINEDEBUG, WINEDLLOVERRIDES) do so.
	Env []string
	// WorkDir is the working directory, an absolute Windows path. Empty is
	// C:\.
	WorkDir string
}

// DefaultMemoryBytes is a machine's memory without Limits.MemoryBytes. x64
// programs do not start with much less.
const DefaultMemoryBytes = 1 << 30

// Limits bounds a machine.
type Limits struct {
	// MemoryBytes is the machine's RAM. Zero is DefaultMemoryBytes. The
	// host commits it only as the machine touches it, except on Windows,
	// where the host commits all of it when the machine is made.
	MemoryBytes uint64
	// CPUs is how much of the host's processor time the machine's processor
	// may use, up to 1: 0.5 is 50 ms in every 100 ms. Zero is no limit.
	CPUs float64
	// ExecTimeout, if non-zero, bounds the wall-clock time of one Exec or
	// Cmd.Run: a program still running at the deadline is hung up.
	ExecTimeout time.Duration
	// MaxExecOutputBytes, if non-zero, caps the standard output and error
	// Exec collects, together: a program that writes more is hung up.
	MaxExecOutputBytes int64
}

// CPUConfig is how the machine's emulated processor runs.
//
// A machine has one processor, on which its threads take turns: that is what
// gives x64 programs the memory order they expect of an x64 processor. Work
// for several of the host's processors is work for several machines.
type CPUConfig struct {
	// JIT is how the machine's code is compiled to native code of the host,
	// if at all. The zero value, NoJIT, interprets it.
	JIT JIT
	// CodeMemoryBytes bounds the memory BasicBlockJIT's translations take.
	// The zero value is go-linux's DefaultCodeMemoryBytes.
	CodeMemoryBytes int64
}

// What is the same for a machine of go-linux.
type (
	// Architecture is the processor of a machine.
	Architecture = linux.Architecture
	// JIT is how a machine's code is compiled to native code of the host.
	JIT = linux.JIT
	// SystemConfig is how a machine's system is set up when it boots.
	SystemConfig = linux.SystemConfig
	// Result is how a program run by Exec ended.
	Result = linux.Result
	// ExitError reports a program that did not exit with code 0, as
	// os/exec's does.
	ExitError = linux.ExitError
	// Terminal is the terminal a Cmd's program runs on.
	Terminal = linux.Terminal
	// Signal is a Linux signal. To a Windows program SIGTERM and SIGKILL
	// are both the end; it is told of none.
	Signal = linux.Signal
)

// The processors a machine may have.
const (
	// ARM64 runs programs for arm64, and programs for x64 through FEX, an
	// emulator in the machine.
	ARM64 = linux.ARM64
	// AMD64 runs programs for x64 only. With BasicBlockJIT, which translates
	// their code itself, those that run much code start faster than on ARM64;
	// without it they are slower.
	AMD64 = linux.AMD64
)

// The ways to run the machine's code: go-linux's.
const (
	NoJIT         = linux.NoJIT
	RegionJIT     = linux.RegionJIT
	BasicBlockJIT = linux.BasicBlockJIT
)

// The signals that end a program.
const (
	SIGKILL = linux.SIGKILL
	SIGTERM = linux.SIGTERM
)

// The errors of go-linux that a machine's methods return.
var (
	// ErrOutputLimit reports a program whose output exceeded
	// Limits.MaxExecOutputBytes.
	ErrOutputLimit = linux.ErrOutputLimit
	// ErrSnapshotBlocked reports a program that could not be paused for a
	// snapshot.
	ErrSnapshotBlocked = linux.ErrSnapshotBlocked
	// ErrStopped reports a machine that has stopped.
	ErrStopped = linux.ErrStopped
)

// wine is the program that runs a Windows program, and its arguments.
const wine = "/usr/bin/wine"

// image is an embedded Wine as go-linux takes it.
type image struct {
	*io.SectionReader
	architecture Architecture
}

func (i image) Config() linux.ImageConfig {
	return linux.ImageConfig{
		Architecture: i.architecture,
		Env: []string{
			"PATH=/usr/bin", "HOME=/home/user", "LANG=C.UTF-8", "WINEPREFIX=/wine", "WINEDEBUG=-all",
		},
		WorkingDir: "/wine/drive_c",
		User:       user,
	}
}

// share is /usr/local/share of an ARM64 machine, where FEX, which runs x64
// programs there, looks for its configuration (fex-emu/Config.json). FEX takes
// it from the environment too, but a program can start another without the
// variables.
//
// TSOEnabled is off: FEX need not order the memory accesses of x64 programs,
// whose threads run on one processor, which sees its own accesses in their
// order.
//
//go:embed fex-emu/Config.json
var share embed.FS

// launchers has cmd/winlaunch, which starts the programs that have no Terminal,
// for each processor of a machine. "make generate" builds them: the same source
// gives the same bytes, which CI compares.
//
//go:generate env GOTOOLCHAIN=go1.25.12 GOFLAGS= GOEXPERIMENT= CGO_ENABLED=0 GOOS=windows GOARCH=arm64 GOARM64=v8.0 go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o winlaunch/arm64/winlaunch.exe ./cmd/winlaunch
//go:generate env GOTOOLCHAIN=go1.25.12 GOFLAGS= GOEXPERIMENT= CGO_ENABLED=0 GOOS=windows GOARCH=amd64 GOAMD64=v1 go build -trimpath -buildvcs=false -ldflags "-s -w -buildid=" -o winlaunch/amd64/winlaunch.exe ./cmd/winlaunch
//go:embed winlaunch
var launchers embed.FS

// launcherDir is where a machine has its launcher, and launcher the program.
const (
	launcherDir = "/usr/local/lib/go-windows"
	launcher    = launcherDir + "/winlaunch.exe"
)

// images open the embedded images, each once: machines share what is
// decompressed of one, and a Snapshot is restored on the image it was taken on.
var images = map[Architecture]func() (*io.SectionReader, error){
	ARM64: sync.OnceValues(arm64.Open),
	AMD64: sync.OnceValues(amd64.Open),
}

// linuxConfig is the Config of go-linux for a machine.
func (c Config) linuxConfig() (linux.Config, error) {
	architecture := c.Architecture
	if architecture == "" {
		architecture = ARM64
	}
	open, ok := images[architecture]
	if !ok {
		return linux.Config{}, fmt.Errorf("windows: Architecture %q is not one of %s and %s", architecture, ARM64, AMD64)
	}
	reader, err := open()
	if err != nil {
		return linux.Config{}, fmt.Errorf("windows: the embedded image: %w", err)
	}
	if c.Limits.CPUs > 1 {
		return linux.Config{}, fmt.Errorf("windows: Limits.CPUs %g is more than the one processor of a machine", c.Limits.CPUs)
	}
	if _, err := wineEnv(c.Process.Env); err != nil {
		return linux.Config{}, err
	}
	launcherFS, err := fs.Sub(launchers, "winlaunch/"+string(architecture))
	if err != nil {
		return linux.Config{}, err
	}
	config := linux.Config{
		Image:   image{reader, architecture},
		Network: c.Network,
		Limits: linux.Limits{
			MemoryBytes:        c.Limits.MemoryBytes,
			CPUs:               c.Limits.CPUs,
			ExecTimeout:        c.Limits.ExecTimeout,
			MaxExecOutputBytes: c.Limits.MaxExecOutputBytes,
		},
		Mounts:   []linux.Mount{{Path: launcherDir, FS: launcherFS, ReadOnly: true}},
		Programs: []linux.Program{owner},
		CPU:      linux.CPUConfig{JIT: c.CPU.JIT, CodeMemoryBytes: c.CPU.CodeMemoryBytes, Count: 1},
		System:   c.System,
	}
	if architecture == ARM64 {
		config.Mounts = append(config.Mounts, linux.Mount{Path: "/usr/local/share", FS: share, ReadOnly: true})
	}
	for _, m := range c.Mounts {
		p, err := parsePath(m.Path)
		if err != nil {
			return linux.Config{}, fmt.Errorf("windows: Mount: %w", err)
		}
		if len(p.names) == 0 && (p.drive == 'c' || p.drive == 'z') {
			return linux.Config{}, fmt.Errorf("windows: Mount: %s is a drive of the machine's own", m.Path)
		}
		config.Mounts = append(config.Mounts, linux.Mount{Path: p.guest(), FS: m.FS, ReadOnly: m.ReadOnly})
	}
	return config, nil
}

// Machine is a running machine that runs Windows programs: Wine on a Linux
// kernel in this process, with the Config it was made with.
type Machine struct {
	vm     *linux.Machine
	config Config
}

// New boots a machine.
func New(config Config) (*Machine, error) {
	c, err := config.linuxConfig()
	if err != nil {
		return nil, err
	}
	if c.Limits.MemoryBytes == 0 {
		c.Limits.MemoryBytes = DefaultMemoryBytes
	}
	vm, err := linux.New(c)
	if err != nil {
		return nil, err
	}
	return newMachine(vm, config)
}

func newMachine(vm *linux.Machine, config Config) (*Machine, error) {
	m := &Machine{vm: vm, config: config}
	if err := m.setUp(context.Background()); err != nil {
		return nil, errors.Join(err, vm.Close())
	}
	return m, nil
}

// setUp makes the machine what the programs' user needs.
func (m *Machine) setUp(ctx context.Context) error {
	var mounts []winPath
	for _, mount := range m.config.Mounts {
		p, err := parsePath(mount.Path)
		if err != nil {
			return err
		}
		mounts = append(mounts, p)
	}
	fsys, err := m.vm.FS(ctx)
	if err != nil {
		return err
	}
	// On Windows, any user may listen on the ports below 1024.
	err = fsys.WriteFile("proc/sys/net/ipv4/ip_unprivileged_port_start", []byte("0"), 0o644)
	if err == nil {
		err = mountsAreSpelledAsTheirDirectories(fsys, mounts)
	}
	if err := errors.Join(err, fsys.Close()); err != nil {
		return err
	}
	var ways []string
	for _, p := range mounts {
		if p.isOwned() {
			for i := range p.names {
				ways = append(ways, winPath{p.drive, p.names[:i]}.guest())
			}
		}
	}
	return m.own(ctx, ways)
}

// Close stops the machine and its programs.
func (m *Machine) Close() error { return m.vm.Close() }

// Exec runs a program to its end and returns its output. A program that exits
// with a non-zero code is a Result, not an error.
func (m *Machine) Exec(ctx context.Context, name string, args ...string) (Result, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	left := new(atomic.Int64)
	left.Store(m.config.Limits.MaxExecOutputBytes)
	stdout, stderr := &execOutput{left: left}, &execOutput{left: left}
	if left.Load() > 0 {
		exceeded := func() { cancel(ErrOutputLimit) }
		stdout.exceeded, stderr.exceeded = exceeded, exceeded
	}
	cmd := m.Command(name, args...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run(ctx)
	result := Result{Stdout: stdout.String(), Stderr: stderr.String()}
	if errors.Is(context.Cause(ctx), ErrOutputLimit) {
		return result, ErrOutputLimit
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		result.ExitCode, result.Signal = exit.ExitCode(), exit.Signal()
		return result, nil
	}
	return result, err
}

// execOutput is a stream of a program Exec runs. exceeded, when set, is called
// when the program's streams have more than the bytes that were left.
type execOutput struct {
	strings.Builder
	left     *atomic.Int64
	exceeded func()
}

func (o *execOutput) Write(p []byte) (int, error) {
	if o.exceeded != nil && o.left.Add(-int64(len(p))) < 0 {
		o.exceeded()
		return len(p), nil
	}
	return o.Builder.Write(p)
}

// Dial connects to an address inside the machine, as a program of it would:
// "tcp" and "127.0.0.1:8080" for a server that listens on its port 8080. The
// network is "tcp", "tcp4" or "tcp6", or for datagrams "udp", "udp4" or "udp6".
//
// The connection needs no network of the machine's. ctx bounds the connecting,
// not the connection.
func (m *Machine) Dial(ctx context.Context, network, address string) (stdnet.Conn, error) {
	return m.vm.Dial(ctx, network, address)
}

// WaitFor waits until a server of the machine takes connections at an address:
// it returns nil once a connection as Dial makes it succeeds, and ctx's error
// if ctx ends first.
func (m *Machine) WaitFor(ctx context.Context, network, address string) error {
	return m.vm.WaitFor(ctx, network, address)
}

// Publish makes an address of the machine reachable from outside it: it listens
// on hostAddress ("127.0.0.1:8080", or with port 0 for a free one) and carries
// each connection to guestAddress ("127.0.0.1:80") inside the machine. The
// network is "tcp" or "udp". Who may connect is decided by hostAddress, like
// for any listener of the host's.
func (m *Machine) Publish(network, hostAddress, guestAddress string) (*PublishedPort, error) {
	return m.vm.Publish(network, hostAddress, guestAddress)
}
