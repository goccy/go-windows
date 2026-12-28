package windows

import (
	"fmt"
	"io/fs"
	"strings"

	linux "github.com/goccy/go-linux"
)

// Mount is a host file system the machine's programs see at Path.
//
// The programs reuse names and attributes they have looked up for up to a
// second, so a change made on the host shows in the machine within a second;
// each write of theirs reaches the host before it returns.
type Mount struct {
	// Path is where the programs see it: a drive (`W:\`), of any letter but
	// C and Z, which are the machine's own, or a directory (`C:\work`). The
	// directory is made if it does not exist.
	Path string
	// FS is the file system: a HostDir (OpenHostDir) for a directory of the
	// host, or any io/fs.FS. The programs can change an io/fs.FS where it
	// has the method for the change: see Mount of go-linux.
	FS fs.FS
	// ReadOnly refuses every change, whatever FS can do.
	ReadOnly bool
}

// HostDir is a directory of the host for a Mount. Whatever the programs do in
// the mount stays inside the directory: no path leads out of it, not through
// ".." and not through a symbolic link.
type HostDir = linux.HostDir

// OpenHostDir opens a directory of the host for a Mount.
func OpenHostDir(path string) (*HostDir, error) { return linux.OpenHostDir(path) }

// mountsAreSpelledAsTheirDirectories returns an error for a mount in a
// directory of the machine that is spelled another way there: Linux made the
// mount in a new directory beside it (`C:\Users` beside `C:\users`), and which
// of the two a program gets is not told.
func mountsAreSpelledAsTheirDirectories(fsys *linux.FS, mounts []winPath) error {
	for _, p := range mounts {
		for i, name := range p.names {
			in := winPath{p.drive, p.names[:i]}
			entries, err := fsys.ReadDir(in.guestName())
			if err != nil {
				return err
			}
			for _, e := range entries {
				if e.Name() != name && strings.EqualFold(e.Name(), name) {
					return fmt.Errorf("windows: Mount: %s: %s has a %q, which has to be spelled so", p, in, e.Name())
				}
			}
		}
	}
	return nil
}
