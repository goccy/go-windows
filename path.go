package windows

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	linux "github.com/goccy/go-linux"
)

// winPath is an absolute Windows path: a drive's letter, in lower case, and the
// names that lead from its root.
type winPath struct {
	drive byte
	names []string
}

// parsePath reads an absolute path with a drive (`C:\dir\file`), with slashes
// of either kind. As in Windows, ".." is resolved in the path itself and does
// not leave the drive.
func parsePath(path string) (winPath, error) {
	bad := func(why string) (winPath, error) {
		return winPath{}, fmt.Errorf("%q: %s", path, why)
	}
	if len(path) < 2 || path[1] != ':' || !isLetter(path[0]) {
		return bad(`not an absolute path with a drive (C:\...)`)
	}
	rest := strings.ReplaceAll(path[2:], `\`, "/")
	if rest != "" && rest[0] != '/' {
		return bad("relative to the drive's working directory")
	}
	p := winPath{drive: path[0] | 0x20}
	for name := range strings.SplitSeq(rest, "/") {
		switch {
		case name == "" || name == ".":
		case name == "..":
			p.names = p.names[:max(len(p.names)-1, 0)]
		case strings.ContainsAny(name, "<>:\"|?*\x00"):
			return bad("a name with a character Windows does not allow")
		default:
			p.names = append(p.names, name)
		}
	}
	return p, nil
}

func isLetter(c byte) bool { return 'a' <= c|0x20 && c|0x20 <= 'z' }

// guestName is the path in the file system of the image, as a name of io/fs.
func (p winPath) guestName() string {
	root := "wine/drive_c"
	if p.drive != 'c' {
		root = "wine/dosdevices/" + string(p.drive) + ":"
	}
	return strings.Join(append([]string{root}, p.names...), "/")
}

// guest is the path as a program of Linux has it.
func (p winPath) guest() string { return "/" + p.guestName() }

func (p winPath) String() string {
	return string(p.drive&^0x20) + `:\` + strings.Join(p.names, `\`)
}

// spelled is p with its names as the file system has them, which Linux tells
// apart by case and Windows does not. The names from the first that does not
// exist on are as they are given.
func (p winPath) spelled(fsys *linux.FS) (winPath, error) {
	if len(p.names) == 0 {
		return p, nil
	}
	if _, err := fsys.Stat(p.guestName()); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return p, err
	}
	names := make([]string, 0, len(p.names))
	for i, name := range p.names {
		entries, err := fsys.ReadDir(winPath{p.drive, names}.guestName())
		if errors.Is(err, fs.ErrNotExist) {
			return winPath{p.drive, append(names, p.names[i:]...)}, nil
		}
		if err != nil {
			return p, err
		}
		found := name
		for _, e := range entries {
			if e.Name() == name {
				found = name
				break
			}
			if strings.EqualFold(e.Name(), name) {
				found = e.Name()
			}
		}
		names = append(names, found)
	}
	return winPath{p.drive, names}, nil
}

// guestPath is the path of Linux for a Windows path of the machine.
func (m *Machine) guestPath(ctx context.Context, path string) (string, error) {
	return m.locate(ctx, path, func(winPath, *linux.FS) error { return nil })
}

// guestDir is guestPath for a directory that has to exist.
func (m *Machine) guestDir(ctx context.Context, path string) (string, error) {
	return m.locate(ctx, path, func(p winPath, fsys *linux.FS) error {
		info, err := fsys.Stat(p.guestName())
		if err != nil {
			return asNamed(err, path)
		}
		if !info.IsDir() {
			return fmt.Errorf("windows: %s is not a directory", path)
		}
		return nil
	})
}

func (m *Machine) locate(ctx context.Context, path string, accept func(winPath, *linux.FS) error) (string, error) {
	p, err := parsePath(path)
	if err != nil {
		return "", fmt.Errorf("windows: %w", err)
	}
	fsys, err := m.vm.FS(ctx)
	if err != nil {
		return "", err
	}
	if p, err = p.spelled(fsys); err == nil {
		err = accept(p, fsys)
	}
	return p.guest(), errors.Join(err, fsys.Close())
}
