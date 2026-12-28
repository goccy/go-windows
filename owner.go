package windows

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	linux "github.com/goccy/go-linux"
)

// The programs run as the user the image's C: drive belongs to, whom Linux
// refuses what a file's attributes and access list deny. The files of mounts
// are this user's too.
const (
	userID = 1000
	user   = "1000:1000"
)

// owner is a program of the machine that gives files to the user. go-linux makes
// files as root (those of its FS and CopyTo, and the directories that lead to a
// mount), which the user's programs could not change. It reads the files' paths
// from its standard input, with a zero byte after each.
var owner = linux.Program{Path: "/usr/local/sbin/go-windows-owner", Run: func(_ context.Context, p *linux.Process) int {
	if err := giveToUser(p); err != nil {
		fmt.Fprintln(p.Stderr(), err) //nolint:errcheck // the exit code tells the failure too
		return 1
	}
	return 0
}}

func giveToUser(p *linux.Process) error {
	names, err := io.ReadAll(p.Stdin())
	if err != nil {
		return err
	}
	for name := range strings.SplitSeq(strings.TrimSuffix(string(names), "\x00"), "\x00") {
		info, err := p.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		// Not those of a mount, which are the user's and may be read-only.
		if info.Sys().(*linux.FileStat).Uid == userID {
			continue
		}
		if err := p.Lchown(name, userID, userID); err != nil {
			return err
		}
	}
	return nil
}

// own gives files to the user, by their paths in the file system of Linux.
// Those that do not exist are left out.
func (m *Machine) own(ctx context.Context, names []string) error {
	if len(names) == 0 {
		return nil
	}
	cmd := m.vm.Command(owner.Path)
	cmd.User = "0:0"
	cmd.Stdin = strings.NewReader(strings.Join(names, "\x00") + "\x00")
	if out, err := cmd.CombinedOutput(ctx); err != nil {
		return fmt.Errorf("windows: giving files to the programs' user: %w: %s", err, out)
	}
	return nil
}

// isOwned reports whether what is made on a path's drive is given to the user.
// Drive Z: is the file system of Linux, whose files are root's.
func (p winPath) isOwned() bool { return p.drive != 'z' }

// missing are the directories on the way to a path, and the path itself, that
// do not exist.
func (p winPath) missing(fsys *linux.FS) ([]string, error) {
	var names []string
	for i := len(p.names); i > 0; i-- {
		at := winPath{p.drive, p.names[:i]}
		_, err := fsys.Lstat(at.guestName())
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		names = append(names, at.guest())
	}
	return names, nil
}

// archived are the paths that unpacking an archive into a directory makes: its
// entries, and the directories that lead to them, which it may leave out. What
// cannot be read as an archive ends them: it is unpacking that tells the error.
func archived(dir string, archive io.Reader) []string {
	seen := map[string]bool{dir: true}
	var names []string
	for r := tar.NewReader(archive); ; {
		header, err := r.Next()
		if err != nil {
			return names
		}
		for name := path.Join(dir, path.Join("/", header.Name)); !seen[name]; name = path.Dir(name) {
			seen[name] = true
			names = append(names, name)
		}
	}
}
