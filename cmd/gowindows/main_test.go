package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// The tests run the command as this test program with asCommand set.
const asCommand = "GO_WINDOWS_TEST_AS_COMMAND"

func TestMain(m *testing.M) {
	if os.Getenv(asCommand) != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

func command(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, args...)
	cmd.Env = append(os.Environ(), asCommand+"=1")
	return cmd
}

// buildProgram builds testdata/program of the module for Windows.
func buildProgram(t *testing.T, arch string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "program.exe")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", path, "../../testdata/program")
	build.Env = append(os.Environ(), "GOOS=windows", "GOARCH="+arch, "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return path
}

func TestRunRunsAProgramOfTheHost(t *testing.T) {
	t.Parallel()
	program := buildProgram(t, "arm64")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("of the host"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) *exec.Cmd {
		cmd := command(t, append([]string{"run"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(cmd.Env, "PWD="+dir) // as a shell and go test do
		return cmd
	}
	for _, path := range []string{"file", filepath.Join(dir, "file")} {
		if filepath.VolumeName(path) != "" {
			continue // a drive of the host is not one of the program's
		}
		if out, err := run(program, "read", path).Output(); err != nil || string(out) != "of the host" {
			t.Errorf("read %s: %q, %v", path, out, err)
		}
	}
	if out, err := run(program, "write", "new", "of the program").CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, out)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "new")); err != nil || string(data) != "of the program" {
		t.Errorf("%q, %v", data, err)
	}
	// Its own directory is not one it may change.
	if err := run(program, "write", program+".new", "x").Run(); err == nil {
		t.Error("the program wrote beside itself")
	}
	exits := run(program, "exit", "42")
	if err := exits.Run(); exits.ProcessState.ExitCode() != 42 {
		t.Errorf("exit 42: %v", err)
	}
	cat := run("-v", dir+":D:", "-e", "X=y", program, "cat")
	cat.Stdin = strings.NewReader("input")
	if out, err := cat.Output(); err != nil || string(out) != "input" {
		t.Errorf("cat: %q, %v", out, err)
	}
	if out, err := run("-w", `C:\windows`, "cmd", "/c", "cd").Output(); err != nil || !strings.EqualFold(strings.TrimSpace(string(out)), `C:\windows`) {
		t.Errorf("a program of the machine: %q, %v", out, err)
	}
	for _, args := range [][]string{{"-jit", "x", program}, {"-dir", "missing", program}, {"-v", "x", program}, {"-w", "x", program}} {
		cmd := run(args...)
		if err := cmd.Run(); cmd.ProcessState.ExitCode() != failed {
			t.Errorf("%q: %v, want exit code %d", args, err, failed)
		}
	}
}

func TestRunEndsTheProgramWhenInterrupted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot be sent an interrupt on Windows")
	}
	t.Parallel()
	cmd := command(t, "run", buildProgram(t, "arm64"), "wait")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(out, make([]byte, len("waiting\n"))); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	const terminated = 128 + 15
	if err := cmd.Wait(); cmd.ProcessState.ExitCode() != terminated {
		t.Errorf("%v, want exit code %d", err, terminated)
	}
}

func TestRunRunsGoTests(t *testing.T) {
	t.Parallel()
	module, err := filepath.Abs("testdata/module")
	if err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"arm64", "amd64"} {
		test := func(env string) (string, error) {
			// Without the command's own flags of this test program.
			exec := command(t, "run", "-dir", module)
			if env != "" {
				exec.Args = append(exec.Args, "-e", env)
			}
			cmd := command(t)
			cmd.Args = []string{"go", "test", "-count=1", "-v", "-exec", strings.Join(exec.Args, " "), "./..."}
			if cmd.Path, err = lookGo(); err != nil {
				t.Fatal(err)
			}
			cmd.Dir = module
			cmd.Env = append(cmd.Env, "GOOS=windows", "GOARCH="+arch, "CGO_ENABLED=0")
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		if out, err := test(""); err != nil || strings.Count(out, "--- PASS") != 4 {
			t.Errorf("%s: %v\n%s", arch, err, out)
		}
		if out, err := test("FAIL=1"); err == nil || !strings.Contains(out, "asked to fail") {
			t.Errorf("%s: a test that fails: %v\n%s", arch, err, out)
		}
	}
}

// TestRunTakesTheMachineOfTheProgram tells the machines apart by a program for
// arm64, which only one of them runs, and one for x64 by what FEX writes.
func TestRunTakesTheMachineOfTheProgram(t *testing.T) {
	t.Parallel()
	programs := map[string]string{"arm64": buildProgram(t, "arm64"), "amd64": buildProgram(t, "amd64")}
	for _, test := range []struct {
		flags []string
		arch  string // of the program
		fails bool
		fex   bool
	}{
		{[]string{"-jit", "basicblock"}, "arm64", false, false},
		{[]string{"-jit", "basicblock"}, "amd64", false, false},
		{nil, "amd64", false, true},
		{[]string{"-jit", "basicblock", "-arch", "arm64"}, "amd64", false, true},
		{[]string{"-arch", "amd64"}, "arm64", true, false},
		{[]string{"-arch", "386"}, "amd64", true, false},
	} {
		cmd := command(t, slices.Concat([]string{"run"}, test.flags, []string{programs[test.arch], "both"})...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if failed := err != nil; failed != test.fails || !failed && string(out) != "to stdout\n" {
			t.Errorf("%q, a program for %s: %q, %q, %v", test.flags, test.arch, out, &stderr, err)
		}
		if fex := !test.fails && stderr.String() != "to stderr\n"; fex != test.fex {
			t.Errorf("%q, a program for %s: standard error is %q", test.flags, test.arch, &stderr)
		}
	}
}

func TestIsX64(t *testing.T) {
	t.Parallel()
	batch := filepath.Join(t.TempDir(), "a.bat")
	if err := os.WriteFile(batch, []byte("@echo off\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{buildProgram(t, "amd64"): true, buildProgram(t, "arm64"): false, batch: false, "": false} {
		if got := isX64(file); got != want {
			t.Errorf("%s: %t, want %t", file, got, want)
		}
	}
}

func lookGo() (string, error) { return exec.LookPath("go") }

func TestVolume(t *testing.T) {
	for spec, want := range map[string]volume{
		"/a/b:D:":             {host: "/a/b", guest: "D:"},
		`/a/b:C:\data:ro`:     {host: "/a/b", guest: `C:\data`, readOnly: true},
		`.:d:/x y`:            {host: ".", guest: "d:/x y"},
		`C:\Users\me:D:\x:ro`: {host: `C:\Users\me`, guest: `D:\x`, readOnly: true},
	} {
		if v, err := parseVolume(spec); err != nil || v != want {
			t.Errorf("%s: %+v, %v, want %+v", spec, v, err, want)
		}
	}
	for _, spec := range []string{"", "/a", "/a:b", ":D:", "/a:D", `C:\a`, "/a:DD:"} {
		if v, err := parseVolume(spec); err == nil {
			t.Errorf("%q: %+v, want an error", spec, v)
		}
	}
}

func TestPort(t *testing.T) {
	for spec, want := range map[string]port{
		"8080:80":          {"tcp", "127.0.0.1:8080", "127.0.0.1:80"},
		"0.0.0.0:0:53/udp": {"udp", "0.0.0.0:0", "127.0.0.1:53"},
		"[::1]:1:2":        {"tcp", "[::1]:1", "127.0.0.1:2"},
	} {
		if p, err := parsePort(spec); err != nil || p != want {
			t.Errorf("%s: %+v, %v, want %+v", spec, p, err, want)
		}
	}
	for _, spec := range []string{"", "80", "80:0", "a:80", "80:70000", "80:80/sctp"} {
		if p, err := parsePort(spec); err == nil {
			t.Errorf("%q: %+v, want an error", spec, p)
		}
	}
}
