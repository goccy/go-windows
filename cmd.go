package windows

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	linux "github.com/goccy/go-linux"
)

// Cmd is a Windows program to run in the machine, in the shape of os/exec.Cmd.
// A Cmd runs once.
//
// An exit code has 8 bits, as Linux's have: of a larger one, not all is told.
// A program that cannot be found is one that ends with exit code 1 and says so.
// Beside what an x64 program writes to its standard error is, on an ARM64
// machine, a line of FEX's, which runs it, at its start.
type Cmd struct {
	m   *Machine
	cmd *linux.Cmd

	// Args is the program and its arguments. The program is a path
	// (`C:\dir\program.exe`, or relative to Dir), or a name that is looked
	// up as Windows does, in the PATH too.
	Args []string
	// Env and Dir override the Config's ProcessConfig when set.
	Env []string
	Dir string

	// Terminal, when set, runs the program on a console, as a program that
	// is used by hand has. Without it the program has a console that is not
	// shown, as on a CI runner, and pipes. On the Terminal its output and its
	// errors both come to Stdout, and its input does not end when Stdin does.
	// Wine reads the keys as Windows does only while the program reads: an
	// Enter or Ctrl-C typed when it does not is none.
	Terminal *Terminal

	// Stdin is the program's standard input. Nil is an empty input.
	Stdin io.Reader
	// Stdout and Stderr receive the program's output. Nil discards it.
	Stdout io.Writer
	Stderr io.Writer
}

// Command returns a Cmd that runs the named program with args.
func (m *Machine) Command(name string, args ...string) *Cmd {
	return &Cmd{m: m, cmd: m.vm.Command(wine), Args: append([]string{name}, args...)}
}

// prepare makes the program of Linux that runs this one.
func (c *Cmd) prepare(ctx context.Context) error {
	if len(c.Args) == 0 {
		return errors.New("windows: no program to run")
	}
	env, err := wineEnv(slices.Concat(c.m.config.Process.Env, c.Env))
	if err != nil {
		return err
	}
	dir := c.Dir
	if dir == "" {
		dir = c.m.config.Process.WorkDir
	}
	if dir != "" {
		if dir, err = c.m.guestDir(ctx, dir); err != nil {
			return err
		}
	}
	c.cmd.Args = []string{wine}
	if c.Terminal == nil {
		c.cmd.Args = append(c.cmd.Args, launcher)
	}
	c.cmd.Args = append(c.cmd.Args, c.Args...)
	c.cmd.Env, c.cmd.Dir, c.cmd.Terminal = env, dir, c.Terminal
	c.cmd.Stdin, c.cmd.Stdout, c.cmd.Stderr = c.Stdin, c.Stdout, c.Stderr
	return nil
}

// Start starts the program. Wait must be called to release it.
func (c *Cmd) Start(ctx context.Context) error {
	if err := c.prepare(ctx); err != nil {
		return err
	}
	return c.cmd.Start(ctx)
}

// Wait waits for the end of a program Start started, and of its output. It
// returns what Run does.
func (c *Cmd) Wait() error { return c.cmd.Wait() }

// Run starts the program and waits for it. It returns nil when the program
// exits with code 0, an *ExitError when it exits otherwise, and another error
// when it could not run or ctx (or Limits.ExecTimeout) ended first; the program
// is then hung up.
func (c *Cmd) Run(ctx context.Context) error {
	if err := c.prepare(ctx); err != nil {
		return err
	}
	return c.cmd.Run(ctx)
}

// Output runs the program and returns its standard output, as os/exec's Output
// does. When the Cmd's Stderr is nil, an *ExitError it returns has the start of
// the program's standard error.
func (c *Cmd) Output(ctx context.Context) ([]byte, error) {
	if err := c.prepare(ctx); err != nil {
		return nil, err
	}
	return c.cmd.Output(ctx)
}

// CombinedOutput runs the program and returns its standard output and error
// together, as os/exec's CombinedOutput does.
func (c *Cmd) CombinedOutput(ctx context.Context) ([]byte, error) {
	if err := c.prepare(ctx); err != nil {
		return nil, err
	}
	return c.cmd.CombinedOutput(ctx)
}

// StdinPipe returns a pipe to the program's standard input, as os/exec's does:
// closing it ends the input. Call it before Start.
func (c *Cmd) StdinPipe() (io.WriteCloser, error) {
	c.cmd.Stdin = c.Stdin
	w, err := c.cmd.StdinPipe()
	c.Stdin = c.cmd.Stdin
	return w, err
}

// StdoutPipe returns a pipe of the program's standard output, which ends when
// the output does. As with os/exec, read it to its end before Wait. Call it
// before Start.
func (c *Cmd) StdoutPipe() (io.ReadCloser, error) {
	c.cmd.Stdout = c.Stdout
	r, err := c.cmd.StdoutPipe()
	c.Stdout = c.cmd.Stdout
	return r, err
}

// StderrPipe is StdoutPipe for the program's standard error.
func (c *Cmd) StderrPipe() (io.ReadCloser, error) {
	c.cmd.Stderr = c.Stderr
	r, err := c.cmd.StderrPipe()
	c.Stderr = c.cmd.Stderr
	return r, err
}

// Signal sends the running program a signal: SIGTERM and SIGKILL end it.
func (c *Cmd) Signal(sig Signal) error { return c.cmd.Signal(sig) }

// Stop ends the running program and waits for its end, which it returns as Wait
// does.
func (c *Cmd) Stop(ctx context.Context) error { return c.cmd.Stop(ctx) }

// Resize tells the running program's Terminal the new size of its window.
func (c *Cmd) Resize(rows, cols int) error { return c.cmd.Resize(rows, cols) }

// String is the program and its arguments, for messages.
func (c *Cmd) String() string { return strings.Join(c.Args, " ") }

// wineEnv is the environment of Linux with which Wine gives a program the
// variables of env. Wine keeps those that mean something to Linux programs from
// Windows ones (the PATH of Linux is not theirs), unless WINE is before the
// name (is_special_env_var and is_ignored_env_var in its
// dlls/ntdll/unix/env.c).
func wineEnv(env []string) ([]string, error) {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("windows: the environment entry %q is not KEY=VALUE", entry)
		}
		// Windows does not tell names apart by case.
		switch upper := strings.ToUpper(name); upper {
		case "TEMP", "TMP":
			return nil, fmt.Errorf("windows: %s cannot be set: Wine takes it from its registry", name)
		case "PATH", "PWD", "HOME", "TMPDIR",
			"SDL_AUDIODRIVER", "SDL_AUDIO_DRIVER", "SDL_VIDEODRIVER", "SDL_VIDEO_DRIVER", "WAYLAND_DISPLAY":
			name = "WINE" + upper
		default:
			for _, prefix := range []string{"XDG_", "NIXPKGS_", "QT_", "VK_"} {
				if strings.HasPrefix(upper, prefix) {
					name = "WINE" + upper
				}
			}
		}
		out = append(out, name+"="+value)
	}
	return out, nil
}
