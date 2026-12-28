package windows_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	stdnet "net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-linux/net"

	windows "github.com/goccy/go-windows"
)

// machines are the processors of the tests' machines, each with those its
// programs may be for.
var machines = map[windows.Architecture][]string{
	windows.ARM64: {"arm64", "amd64"},
	windows.AMD64: {"amd64"},
}

// onEachMachine runs a test for each processor of a machine, with the
// processors of the programs it is to run there.
func onEachMachine(t *testing.T, test func(t *testing.T, machine windows.Architecture, archs []string)) {
	t.Parallel()
	for machine, archs := range machines {
		t.Run(string(machine), func(t *testing.T) {
			t.Parallel()
			test(t, machine, archs)
		})
	}
}

// programs is a directory with testdata/program and the program wine-image
// tests its image with, for each processor.
var programs string

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "go-windows-test")
		if err != nil {
			panic(err)
		}
		defer func() {
			if err := os.RemoveAll(dir); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}()
		programs = dir
		var wg sync.WaitGroup
		for _, arch := range machines[windows.ARM64] {
			for name, pkg := range map[string]string{"program": "./testdata/program", "probe": "github.com/goccy/wine-image/cmd/probe"} {
				wg.Go(func() {
					build := exec.Command("go", "build", "-o", filepath.Join(dir, name+"-"+arch+".exe"), pkg)
					build.Env = append(os.Environ(), "GOOS=windows", "GOARCH="+arch, "CGO_ENABLED=0")
					if out, err := build.CombinedOutput(); err != nil {
						panic(fmt.Sprintf("go build %s: %v\n%s", pkg, err, out))
					}
				})
			}
		}
		wg.Wait()
		return m.Run()
	}())
}

// newMachine is a machine that has programs on drive P:.
func newMachine(t *testing.T, machine windows.Architecture, config windows.Config) *windows.Machine {
	t.Helper()
	config.Architecture = machine
	config.Mounts = append(config.Mounts, hostDir(t, `P:\`, programs, true))
	// The JIT is for hosts that have it.
	if (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
		config.CPU.JIT = windows.BasicBlockJIT
	}
	m, err := windows.New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}

func hostDir(t *testing.T, path, dir string, readOnly bool) windows.Mount {
	t.Helper()
	d, err := windows.OpenHostDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	return windows.Mount{Path: path, FS: d, ReadOnly: readOnly}
}

func program(arch string) string { return `P:\program-` + arch + `.exe` }

// description is what the program says of how it was started.
type description struct {
	Args []string
	Dir  string
	Env  map[string]string
}

func describe(t *testing.T, cmd *windows.Cmd) description {
	t.Helper()
	out, err := cmd.Output(t.Context())
	if err != nil {
		t.Fatalf("%v: %v", cmd, err)
	}
	var d description
	if err := json.Unmarshal(out, &d); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	return d
}

// TestWindowsAPIs runs the program wine-image tests its image with: the
// registry, files, COM, windows, drawing and TLS.
func TestWindowsAPIs(t *testing.T) { onEachMachine(t, testWindowsAPIs) }

func testWindowsAPIs(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for _, arch := range archs {
		out, err := m.Command(`P:\probe-` + arch + `.exe`).CombinedOutput(t.Context())
		t.Logf("%s\n%s", arch, out)
		if err != nil {
			t.Error(err)
		}
	}
}

func TestCmdStartsTheProgramAsItSays(t *testing.T) {
	onEachMachine(t, testCmdStartsTheProgramAsItSays)
}

func testCmdStartsTheProgramAsItSays(t *testing.T, machine windows.Architecture, archs []string) {
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "Sub", "日本語"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := newMachine(t, machine, windows.Config{
		Mounts:  []windows.Mount{hostDir(t, "W:", work, false), hostDir(t, `C:\work`, work, false)},
		Process: windows.ProcessConfig{Env: []string{"FROM=config", "KEPT=yes"}, WorkDir: `w:\sub`},
	})
	args := []string{"describe", "a b", `q"uote`, `back\`, `C:\dir with space\`, "", "日本語", "%PATH%", "*"}
	for _, arch := range archs {
		cmd := m.Command(program(arch), args...)
		cmd.Env = []string{"FROM=cmd", "ANOTHER=値 x", `Path=D:\tools`, "HOME=home"}
		d := describe(t, cmd)
		if !slices.Equal(d.Args, args[1:]) {
			t.Errorf("%s: the arguments are %q, want %q", arch, d.Args, args[1:])
		}
		if !strings.EqualFold(d.Dir, `W:\sub`) {
			t.Errorf("%s: the working directory is %s", arch, d.Dir)
		}
		for name, want := range map[string]string{"FROM": "cmd", "KEPT": "yes", "ANOTHER": "値 x", "HOME": "home"} {
			if d.Env[name] != want {
				t.Errorf("%s: %s is %q, want %q", arch, name, d.Env[name], want)
			}
		}
		if path := d.Env["PATH"]; !strings.HasPrefix(path, `D:\tools`) || !strings.Contains(strings.ToLower(path), `c:\windows\system32`) {
			t.Errorf("%s: PATH is %q", arch, path)
		}
	}
	for dir, want := range map[string]string{`C:\`: `C:\`, `W:\`: `W:\`, `c:\WORK\SUB\日本語`: `C:\work\Sub\日本語`, `C:\Windows`: `C:\windows`} {
		cmd := m.Command(program(archs[0]), "describe")
		cmd.Dir = dir
		if d := describe(t, cmd); !strings.EqualFold(d.Dir, want) {
			t.Errorf("Dir %s: the working directory is %s, want %s", dir, d.Dir, want)
		}
	}
	for _, dir := range []string{"sub", `W:\missing`, `C:\windows\win.ini`} {
		cmd := m.Command(program(archs[0]), "describe")
		cmd.Dir = dir
		if err := cmd.Run(t.Context()); err == nil {
			t.Errorf("Dir %s: no error", dir)
		}
	}
}

// TestProgramWithoutEnvironment starts a program from one that gives it no
// environment, as the shell of MSYS2 does: what the machine itself needs must
// not be lost with it.
func TestProgramWithoutEnvironment(t *testing.T) { onEachMachine(t, testProgramWithoutEnvironment) }

func testProgramWithoutEnvironment(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for _, arch := range archs {
		out, err := m.Command(program(arch), "bare", "unaligned").Output(t.Context())
		if err != nil || string(out) != "0x200000001\n" {
			t.Errorf("%s: %q, %v", arch, out, err)
		}
	}
}

func TestCmdTellsOutputAndExitCode(t *testing.T) { onEachMachine(t, testCmdTellsOutputAndExitCode) }

func testCmdTellsOutputAndExitCode(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for _, arch := range archs {
		for _, code := range []int{0, 1, 3, 255} {
			err := m.Command(program(arch), "exit", fmt.Sprint(code)).Run(t.Context())
			var exit *windows.ExitError
			if code == 0 && err != nil || code != 0 && (!errors.As(err, &exit) || exit.ExitCode() != code) {
				t.Errorf("%s: exit %d: %v", arch, code, err)
			}
		}
		result, err := m.Exec(t.Context(), program(arch), "both")
		if err != nil || result.Stdout != "to stdout\n" || !strings.HasSuffix(result.Stderr, "to stderr\n") {
			t.Errorf("%s: %+v, %v", arch, result, err)
		}
		if result, err := m.Exec(t.Context(), program(arch), "exit", "7"); err != nil || result.ExitCode != 7 {
			t.Errorf("%s: %+v, %v", arch, result, err)
		}
		if result, err := m.Exec(t.Context(), program(arch), "child", "9"); err != nil || result.Stdout != "exit status 9\n" {
			t.Errorf("%s: a child: %+v, %v", arch, result, err)
		}
		cat := m.Command(program(arch), "cat")
		input := strings.Repeat("0123456789abcdef\r\n", 20_000)
		cat.Stdin = strings.NewReader(input)
		if out, err := cat.Output(t.Context()); err != nil || string(out) != input {
			t.Errorf("%s: cat wrote %d bytes of %d, %v", arch, len(out), len(input), err)
		}
	}
	if out, err := m.Command("cmd", "/c", "echo", "hello").Output(t.Context()); err != nil || strings.TrimSpace(string(out)) != "hello" {
		t.Errorf("cmd: %q, %v", out, err)
	}
	if err := m.Command("no-such-program").Run(t.Context()); err == nil {
		t.Error("a program that does not exist ran")
	}
}

// TestProgramHasConsoleAndPipes: PowerShell does nothing without the one, and
// Node.js cannot write without the others.
func TestProgramHasConsoleAndPipes(t *testing.T) { onEachMachine(t, testProgramHasConsoleAndPipes) }

func testProgramHasConsoleAndPipes(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for _, arch := range archs {
		out, err := m.Command(program(arch), "streams").Output(t.Context())
		if err != nil || string(out) != "console true\npipe true\npipe true\npipe true\n" {
			t.Errorf("%s: %q, %v", arch, out, err)
		}
	}
}

// TestProgramLeavesAnotherRunning starts a server from a program that ends.
func TestProgramLeavesAnotherRunning(t *testing.T) { onEachMachine(t, testProgramLeavesAnotherRunning) }

func testProgramLeavesAnotherRunning(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for i, arch := range archs {
		address := fmt.Sprintf("127.0.0.1:%d", 8080+i)
		if err := m.Command(program(arch), "leave", "serve", address).Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		if err := m.WaitFor(ctx, "tcp", address); err != nil {
			t.Errorf("%s: %v", arch, err)
		}
	}
}

func TestCmdPipes(t *testing.T) { onEachMachine(t, testCmdPipes) }

func testCmdPipes(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	cmd := m.Command(program(archs[0]), "cat")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.StdoutPipe(); err == nil {
		t.Error("a second StdoutPipe")
	}
	if err := cmd.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"one\n", "two\n"} {
		if _, err := io.WriteString(in, line); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(line))
		if _, err := io.ReadFull(out, got); err != nil || string(got) != line {
			t.Errorf("%q, %v, want %q", got, err, line)
		}
	}
	if err := in.Close(); err != nil {
		t.Error(err)
	}
	if rest, err := io.ReadAll(out); err != nil || len(rest) != 0 {
		t.Errorf("%q, %v after the end", rest, err)
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
}

func TestCmdIsEnded(t *testing.T) { onEachMachine(t, testCmdIsEnded) }

func testCmdIsEnded(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for _, arch := range archs {
		for name, end := range map[string]func(cmd *windows.Cmd) error{
			"SIGTERM": func(cmd *windows.Cmd) error { return errors.Join(cmd.Signal(windows.SIGTERM), cmd.Wait()) },
			"SIGKILL": func(cmd *windows.Cmd) error { return errors.Join(cmd.Signal(windows.SIGKILL), cmd.Wait()) },
			"Stop":    func(cmd *windows.Cmd) error { return cmd.Stop(t.Context()) },
		} {
			cmd := m.Command(program(arch), "wait")
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(t.Context()); err != nil {
				t.Fatal(err)
			}
			line := make([]byte, len("waiting\n"))
			if _, err := io.ReadFull(out, line); err != nil {
				t.Fatal(err)
			}
			err = end(cmd)
			var exit *windows.ExitError
			if !errors.As(err, &exit) || exit.Signal() == 0 {
				t.Errorf("%s, %s: %v", arch, name, err)
			}
		}
		// None of them is left.
		out, err := m.Command("tasklist").Output(t.Context())
		if err != nil || len(out) == 0 || strings.Contains(string(out), "program-") {
			t.Errorf("%s: %v\n%s", arch, err, out)
		}
	}
}

func TestLimits(t *testing.T) { onEachMachine(t, testLimits) }

func testLimits(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{Limits: windows.Limits{MaxExecOutputBytes: 1000, CPUs: 0.9}})
	if result, err := m.Exec(t.Context(), "cmd", "/c", `dir C:\windows\system32`); !errors.Is(err, windows.ErrOutputLimit) || len(result.Stdout) > 1000 {
		t.Errorf("%d bytes, %v, want ErrOutputLimit", len(result.Stdout), err)
	}
	if result, err := m.Exec(t.Context(), "cmd", "/c", "echo", "hello"); err != nil || strings.TrimSpace(result.Stdout) != "hello" {
		t.Errorf("%+v, %v", result, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cmd := m.Command(program(archs[0]), "wait")
	cmd.Stdout = writer(func(p []byte) { cancel() })
	if err := cmd.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("%v, want context.Canceled", err)
	}
	if _, err := windows.New(windows.Config{Limits: windows.Limits{CPUs: 2}}); err == nil {
		t.Error("a machine with two processors")
	}
}

type writer func(p []byte)

func (w writer) Write(p []byte) (int, error) { w(p); return len(p), nil }

func TestMountsShowTheHostsFiles(t *testing.T) { onEachMachine(t, testMountsShowTheHostsFiles) }

func testMountsShowTheHostsFiles(t *testing.T, machine windows.Architecture, archs []string) {
	rw, ro := t.TempDir(), t.TempDir()
	for _, dir := range []string{rw, ro} {
		if err := os.WriteFile(filepath.Join(dir, "File.txt"), []byte("of the host"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := newMachine(t, machine, windows.Config{Mounts: []windows.Mount{hostDir(t, `W:\`, rw, false), hostDir(t, `C:\data\ro`, ro, true)}})
	for _, arch := range archs {
		for _, path := range []string{`W:\FILE.TXT`, `c:/Data/RO/file.txt`} {
			if out, err := m.Command(program(arch), "read", path).Output(t.Context()); err != nil || string(out) != "of the host" {
				t.Errorf("%s: %s: %q, %v", arch, path, out, err)
			}
		}
		if err := m.Command(program(arch), "write", `W:\new-`+arch, "of the program").Run(t.Context()); err != nil {
			t.Error(err)
		}
		if data, err := os.ReadFile(filepath.Join(rw, "new-"+arch)); err != nil || string(data) != "of the program" {
			t.Errorf("%s: %q, %v", arch, data, err)
		}
		if err := m.Command(program(arch), "write", `C:\data\ro\new`, "x").Run(t.Context()); err == nil {
			t.Errorf("%s: a read-only mount was written", arch)
		}
	}
	for _, path := range []string{`C:\`, `Z:`, "work", `C:\Users\x`} {
		if m, err := windows.New(windows.Config{Mounts: []windows.Mount{hostDir(t, path, rw, false)}}); err == nil {
			t.Errorf("a mount at %s", path)
			if err := m.Close(); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestFSIsTheProgramsFileSystem(t *testing.T) { onEachMachine(t, testFSIsTheProgramsFileSystem) }

func testFSIsTheProgramsFileSystem(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	fsys, err := m.FS(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fsys.Close(); err != nil {
			t.Error(err)
		}
	}()
	drives, err := fs.ReadDir(fsys, ".")
	names := []string{}
	for _, d := range drives {
		if !d.IsDir() {
			t.Errorf("%s is no directory", d.Name())
		}
		names = append(names, d.Name())
	}
	if err != nil || !slices.Equal(names, []string{"c:", "p:", "z:"}) {
		t.Errorf("the drives are %q, %v", names, err)
	}
	if err := fsys.Mkdir("C:/Dir", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fsys.WriteFile("c:/dir/Name.txt", []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := m.Command(program(archs[0]), "read", `C:\DIR\name.TXT`).Output(t.Context()); err != nil || string(out) != "one" {
		t.Errorf("the program read %q, %v", out, err)
	}
	if err := m.Command(program(archs[0]), "write", `C:\dir\second`, "two").Run(t.Context()); err != nil {
		t.Error(err)
	}
	if data, err := fsys.ReadFile("C:/DIR/SECOND"); err != nil || string(data) != "two" {
		t.Errorf("read %q, %v", data, err)
	}
	if err := fsys.Rename("c:/dir/second", "c:/dir/third"); err != nil {
		t.Error(err)
	}
	var walked []string
	if err := fs.WalkDir(fsys, "c:/dir", func(path string, _ fs.DirEntry, err error) error {
		walked = append(walked, path)
		return err
	}); err != nil || !slices.Equal(walked, []string{"c:/dir", "c:/dir/Name.txt", "c:/dir/third"}) {
		t.Errorf("walked %q, %v", walked, err)
	}
	if err := fsys.Remove("c:/dir/THIRD"); err != nil {
		t.Error(err)
	}
	for name, want := range map[string]error{"c:/dir/third": fs.ErrNotExist, "q:/a": fs.ErrNotExist, "wine": fs.ErrNotExist, "/c:": fs.ErrInvalid, `c:\dir`: fs.ErrInvalid, "c:/../d:": fs.ErrInvalid} {
		_, err := fsys.Stat(name)
		var pe *fs.PathError
		if !errors.Is(err, want) || !errors.As(err, &pe) || pe.Path != name {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
}

func TestCopyArchives(t *testing.T) { onEachMachine(t, testCopyArchives) }

func testCopyArchives(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	if err := w.WriteHeader(&tar.Header{Name: "in/file", Mode: 0o644, Size: 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.CopyTo(t.Context(), `C:\USERS\made`, &archive); err != nil {
		t.Fatal(err)
	}
	if out, err := m.Command(program(archs[0]), "read", `C:\users\made\in\file`).Output(t.Context()); err != nil || string(out) != "abc" {
		t.Errorf("the program read %q, %v", out, err)
	}
	var copied bytes.Buffer
	if err := m.CopyFrom(t.Context(), `c:\users\MADE\in`, &copied); err != nil {
		t.Fatal(err)
	}
	var names []string
	for r := tar.NewReader(&copied); ; {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
	}
	if !slices.Equal(names, []string{"in/", "in/file"}) {
		t.Errorf("the archive has %q", names)
	}
	var failed *windows.CopyError
	if err := m.CopyFrom(t.Context(), `C:\missing`, io.Discard); !errors.As(err, &failed) || failed.Path != `C:\missing` {
		t.Errorf("%v, want a CopyError of C:\\missing", err)
	}
}

// What is made from outside is the programs' to change.
func TestProgramsChangeWhatWasMadeForThem(t *testing.T) {
	onEachMachine(t, testProgramsChangeWhatWasMadeForThem)
}

func testProgramsChangeWhatWasMadeForThem(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{Mounts: []windows.Mount{hostDir(t, `C:\way\to\ro`, t.TempDir(), true)}})
	fsys, err := m.FS(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fsys.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := fsys.Mkdir("c:/made", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fsys.WriteFile("c:/made/file", []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	// An archive of another user, which leaves the directory of its file out.
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	if err := w.WriteHeader(&tar.Header{Name: "in/file", Mode: 0o644, Uid: 501, Gid: 20}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.CopyTo(t.Context(), `C:\copied\to`, &archive); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		`C:\made\file`, `C:\made\new`, `C:\copied\new`, `C:\copied\to\new`, `C:\copied\to\in\file`, `C:\copied\to\in\new`,
		`C:\way\new`, `C:\way\to\new`,
	} {
		if out, err := m.Command(program(archs[0]), "write", path, "two").CombinedOutput(t.Context()); err != nil {
			t.Errorf("%v: %s", err, out)
		}
	}
	if data, err := fsys.ReadFile("c:/made/file"); err != nil || string(data) != "two" {
		t.Errorf("read %q, %v", data, err)
	}
}

func TestProgramIsRefusedReadOnlyFiles(t *testing.T) {
	onEachMachine(t, testProgramIsRefusedReadOnlyFiles)
}

func testProgramIsRefusedReadOnlyFiles(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	fsys, err := m.FS(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := fsys.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := fsys.WriteFile("c:/file", []byte("one"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, arch := range archs {
		if err := m.Command(program(arch), "write", `C:\file`, "two").Run(t.Context()); err == nil {
			t.Errorf("%s: a read-only file was written", arch)
		}
	}
	if data, err := fsys.ReadFile("c:/file"); err != nil || string(data) != "one" {
		t.Errorf("read %q, %v", data, err)
	}
}

func TestNetwork(t *testing.T) { onEachMachine(t, testNetwork) }

func testNetwork(t *testing.T, machine windows.Architecture, archs []string) {
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "from the host") //nolint:errcheck // the client tells
	})}
	listener, err := stdnet.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve(listener) //nolint:errcheck // ends with Close
	defer server.Close()      //nolint:errcheck // the test has ended
	m := newMachine(t, machine, windows.Config{Network: windows.NetworkConfig{
		Allow: []*net.AllowPolicy{net.Allow("203.0.113.7").Port(80)},
		Connect: func(ctx context.Context, to net.Destination) (stdnet.Conn, error) {
			var d stdnet.Dialer
			return d.DialContext(ctx, "tcp", listener.Addr().String())
		},
	}})
	for _, arch := range archs {
		if out, err := m.Command(program(arch), "get", "http://203.0.113.7/").Output(t.Context()); err != nil || string(out) != "from the host" {
			t.Errorf("%s: %q, %v", arch, out, err)
		}
		if out, err := m.Command(program(arch), "get", "http://203.0.113.8/").Output(t.Context()); err == nil {
			t.Errorf("%s: reached another host: %q", arch, out)
		}
	}
}

func TestPublish(t *testing.T) { onEachMachine(t, testPublish) }

func testPublish(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for i, arch := range archs {
		// Below 1024, where Linux by default lets only root listen.
		address := fmt.Sprintf("127.0.0.1:%d", 80+i)
		cmd := m.Command(program(arch), "serve", address)
		if err := cmd.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		if err := m.WaitFor(t.Context(), "tcp", address); err != nil {
			t.Fatal(err)
		}
		port, err := m.Publish("tcp", "127.0.0.1:0", address)
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Get("http://" + port.Addr().String() + "/path")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		err = errors.Join(err, response.Body.Close())
		if err != nil || string(body) != "served /path" {
			t.Errorf("%s: %q, %v", arch, body, err)
		}
		var exit *windows.ExitError
		if err := cmd.Stop(t.Context()); !errors.As(err, &exit) {
			t.Error(err)
		}
	}
}

func TestTerminal(t *testing.T) { onEachMachine(t, testTerminal) }

func testTerminal(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	for _, arch := range archs {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		cmd := m.Command(program(arch), "line")
		cmd.Terminal = &windows.Terminal{}
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Start(ctx); err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		// An Enter counts only while the program reads, and nothing tells
		// when it does: the line is typed until one is taken.
		for ended != nil {
			select {
			case err := <-ended:
				if err != nil || !strings.Contains(out.String(), "typed <hello>") {
					t.Errorf("%s: %q, %v", arch, out.String(), err)
				}
				ended = nil
			case <-time.After(100 * time.Millisecond):
				io.WriteString(in, "hello\r") //nolint:errcheck // the program may have ended
			}
		}
	}
}

func TestUnknownArchitecture(t *testing.T) {
	if m, err := windows.New(windows.Config{Architecture: "386"}); err == nil {
		t.Error("a machine for 386", m.Close())
	}
}

func TestSnapshotRestores(t *testing.T) { onEachMachine(t, testSnapshotRestores) }

func testSnapshotRestores(t *testing.T, machine windows.Architecture, archs []string) {
	m := newMachine(t, machine, windows.Config{})
	if err := m.Command(program(archs[0]), "write", `C:\kept`, "in the snapshot").Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	s, err := m.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	other := map[windows.Architecture]windows.Architecture{windows.ARM64: windows.AMD64, windows.AMD64: windows.ARM64}[machine]
	if m, err := windows.Restore(s, windows.Config{Architecture: other}); err == nil {
		t.Errorf("restored as %s: %v", other, m.Close())
	}
	for range 2 {
		start := time.Now()
		restored, err := windows.Restore(s, windows.Config{Architecture: machine, Mounts: []windows.Mount{hostDir(t, `P:\`, programs, true)}})
		if err != nil {
			t.Fatal(err)
		}
		for _, arch := range archs {
			if out, err := restored.Command(program(arch), "read", `C:\kept`).Output(t.Context()); err != nil || string(out) != "in the snapshot" {
				t.Errorf("%s: %q, %v", arch, out, err)
			}
		}
		t.Log(time.Since(start))
		if err := restored.Close(); err != nil {
			t.Error(err)
		}
	}
}
