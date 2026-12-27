//go:build windows

// Command winlaunch runs in the machine and starts the program of a Cmd there
// as a CI runner of Windows does: with a console that has no window, and with
// pipes of Windows as its standard input, output and error.
//
//	winlaunch PROGRAM [ARG...]
//
// Wine by itself gives a program that is started from Linux without a terminal
// no console at all, and the pipes of Linux, which are no pipes to a Windows
// program. PowerShell does nothing then, and Node.js fails at its first output.
//
// Package windows embeds it: see its go:generate lines.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

func main() {
	code, err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, "winlaunch:", err)
		os.Exit(1)
	}
	os.Exit(code)
}

func run() (int, error) {
	if len(os.Args) < 2 {
		return 0, errors.New("no program to run")
	}
	job, err := newJob()
	if err != nil {
		return 0, err
	}
	// The rest of the command line goes on as it is.
	line := withoutProgram(commandLine())
	var program *exec.Cmd
	var input io.WriteCloser
	path, err := searchPath(os.Args[1])
	if err == nil {
		program, input, err = start(path, line)
	}
	if err != nil {
		// What is no program may be a document that has one, and Wine's
		// start says so if there is none, as without winlaunch.
		path = filepath.Join(os.Getenv("SystemRoot"), "system32", "start.exe")
		if program, input, err = start(path, "start.exe /exec "+line); err != nil {
			return 0, err
		}
	}
	// The program may end before its input does: nothing waits for this.
	go func() {
		io.Copy(input, os.Stdin) //nolint:errcheck // the program need not read it all
		input.Close()            //nolint:errcheck // see above
	}()
	err = program.Wait()
	// What the program left running runs on.
	if err := job.setKillOnClose(false); err != nil {
		return 0, err
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}

// start starts a program with a command line, and returns its input.
func start(path, line string) (*exec.Cmd, io.WriteCloser, error) {
	const createNoWindow = 0x08000000
	cmd := &exec.Cmd{
		Path: path,
		// Not the files themselves: a pipe is made for each.
		Stdout:      struct{ io.Writer }{os.Stdout},
		Stderr:      struct{ io.Writer }{os.Stderr},
		SysProcAttr: &syscall.SysProcAttr{CmdLine: line, CreationFlags: createNoWindow},
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	return cmd, input, cmd.Start()
}

// commandLine is this process's command line as it was given.
func commandLine() string {
	start, length := syscall.GetCommandLine(), 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(start), 2*length)) != 0 {
		length++
	}
	return syscall.UTF16ToString(unsafe.Slice(start, length))
}

// withoutProgram is a command line without its first argument, the program.
func withoutProgram(line string) string {
	// The program ends at a quote if it begins with one, and nothing is
	// escaped in it.
	if rest, ok := strings.CutPrefix(line, `"`); ok {
		_, line, _ = strings.Cut(rest, `"`)
	} else if end := strings.IndexAny(line, " \t"); end >= 0 {
		line = line[end:]
	} else {
		line = ""
	}
	return strings.TrimLeft(line, " \t")
}

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	searchPathW              = kernel32.NewProc("SearchPathW")
	createJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	setInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	assignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
)

// searchPath finds a program as Windows does: in the working directory, the
// directories of Windows and the PATH, with .exe if it has no extension.
func searchPath(name string) (string, error) {
	file, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", err
	}
	extension, err := syscall.UTF16PtrFromString(".exe")
	if err != nil {
		return "", err
	}
	for path := make([]uint16, syscall.MAX_PATH); ; {
		n, _, err := searchPathW.Call(0, uintptr(unsafe.Pointer(file)), uintptr(unsafe.Pointer(extension)),
			uintptr(len(path)), uintptr(unsafe.Pointer(&path[0])), 0)
		if n == 0 {
			return "", err
		}
		if int(n) < len(path) {
			return syscall.UTF16ToString(path[:n]), nil
		}
		path = make([]uint16, n)
	}
}

// job is a job object this process is in, with the programs it starts.
type job syscall.Handle

// newJob makes a job whose programs end when this process is ended: a signal
// that ends the program of a Cmd ends this process.
func newJob() (job, error) {
	handle, _, err := createJobObjectW.Call(0, 0)
	if handle == 0 {
		return 0, fmt.Errorf("CreateJobObject: %w", err)
	}
	if err := job(handle).setKillOnClose(true); err != nil {
		return 0, err
	}
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, err
	}
	if ok, _, err := assignProcessToJobObject.Call(handle, uintptr(self)); ok == 0 {
		return 0, fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	return job(handle), nil
}

// setKillOnClose says whether the job's programs end with its last handle,
// which this process has.
func (j job) setKillOnClose(kill bool) error {
	const (
		extendedLimitInformation = 9
		limitKillOnJobClose      = 0x2000
	)
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	var limits struct {
		perProcessUserTime, perJobUserTime int64
		limitFlags                         uint32
		minimumWorkingSet                  uintptr
		maximumWorkingSet                  uintptr
		activeProcesses                    uint32
		affinity                           uintptr
		priorityClass, schedulingClass     uint32
		ioCounters                         [6]uint64
		memory                             [4]uintptr
	}
	if kill {
		limits.limitFlags = limitKillOnJobClose
	}
	ok, _, err := setInformationJobObject.Call(uintptr(j), extendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	if ok == 0 {
		return fmt.Errorf("SetInformationJobObject: %w", err)
	}
	return nil
}
