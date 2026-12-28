package windows

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"time"

	linux "github.com/goccy/go-linux"
)

// FS is a machine's file system as its programs see it, as an io/fs.FS. It also
// has changes (WriteFile, Mkdir, Remove, Rename, Link, Chmod, Chtimes), so that
// a machine's FS can be another machine's Mount.
//
// Names are io/fs names, slash-separated, that begin with a drive:
// "c:/windows/system32". The root (".") has the drives. As in Windows, the case
// of a name does not matter. Its methods may be called from several goroutines
// at once.
//
// It is not refused what a file's attributes and access list deny the programs.
// What it makes belongs to the user they run as, which takes a few milliseconds
// for each new file or directory: CopyTo is faster for many.
type FS struct {
	fs *linux.FS
	m  *Machine
}

// FS opens the machine's file system. Close it when it is not needed any more.
func (m *Machine) FS(ctx context.Context) (*FS, error) {
	fsys, err := m.vm.FS(ctx)
	if err != nil {
		return nil, err
	}
	return &FS{fsys, m}, nil
}

// Close closes the FS. Files it opened stop working.
func (f *FS) Close() error { return f.fs.Close() }

// guestName is the name in the file system of Linux.
func (f *FS) guestName(op, name string) (string, error) {
	fail := func(err error) (string, error) {
		return "", &fs.PathError{Op: op, Path: name, Err: err}
	}
	if !fs.ValidPath(name) || strings.Contains(name, `\`) {
		return fail(fs.ErrInvalid)
	}
	if name == "." {
		return "wine/dosdevices", nil
	}
	if drive, _, _ := strings.Cut(name, "/"); !isDrive(drive) {
		return fail(fs.ErrNotExist)
	}
	p, err := parsePath(name)
	if err != nil {
		return fail(fs.ErrInvalid)
	}
	p, err = p.spelled(f.fs)
	if err != nil {
		return "", asNamed(err, name)
	}
	return p.guestName(), nil
}

func isDrive(name string) bool { return len(name) == 2 && isLetter(name[0]) && name[1] == ':' }

// asNamed gives an error the name that was asked for.
func asNamed(err error, name string) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return &fs.PathError{Op: pe.Op, Path: name, Err: pe.Err}
	}
	return err
}

// Open opens a file or directory for reading.
func (f *FS) Open(name string) (fs.File, error) {
	guest, err := f.guestName("open", name)
	if err != nil {
		return nil, err
	}
	file, err := f.fs.Open(guest)
	if err != nil {
		return nil, asNamed(err, name)
	}
	if name == "." {
		return &root{File: file, fs: f}, nil
	}
	return file, nil
}

// root is the open directory of the drives.
type root struct {
	fs.File
	fs   *FS
	rest []fs.DirEntry
	read bool
}

func (r *root) ReadDir(n int) ([]fs.DirEntry, error) {
	if !r.read {
		entries, err := r.fs.ReadDir(".")
		if err != nil {
			return nil, err
		}
		r.rest, r.read = entries, true
	}
	if n <= 0 {
		n = len(r.rest)
	} else if len(r.rest) == 0 {
		return nil, io.EOF
	}
	entries := r.rest[:min(n, len(r.rest))]
	r.rest = r.rest[len(entries):]
	return entries, nil
}

// Stat describes a file.
func (f *FS) Stat(name string) (fs.FileInfo, error) {
	guest, err := f.guestName("stat", name)
	if err != nil {
		return nil, err
	}
	info, err := f.fs.Stat(guest)
	if err != nil {
		return nil, asNamed(err, name)
	}
	if name == "." || isDrive(name) {
		return named{info, name}, nil
	}
	return info, nil
}

// named is the root or a drive, which Linux has under another name.
type named struct {
	fs.FileInfo
	name string
}

func (n named) Name() string { return n.name }

// ReadDir lists a directory, sorted by name.
func (f *FS) ReadDir(name string) ([]fs.DirEntry, error) {
	guest, err := f.guestName("readdir", name)
	if err != nil {
		return nil, err
	}
	entries, err := f.fs.ReadDir(guest)
	if err != nil || name != "." {
		return entries, asNamed(err, name)
	}
	// Wine has devices beside the drives, and drives as symbolic links.
	drives := []fs.DirEntry{}
	for _, e := range entries {
		if isDrive(e.Name()) {
			info, err := f.Stat(e.Name())
			if err != nil {
				return nil, err
			}
			drives = append(drives, fs.FileInfoToDirEntry(info))
		}
	}
	return drives, nil
}

// ReadFile reads a whole file.
func (f *FS) ReadFile(name string) ([]byte, error) {
	guest, err := f.guestName("open", name)
	if err != nil {
		return nil, err
	}
	data, err := f.fs.ReadFile(guest)
	return data, asNamed(err, name)
}

// WriteFile writes a whole file, made with perm if it does not exist.
func (f *FS) WriteFile(name string, data []byte, perm fs.FileMode) error {
	guest, err := f.guestName("open", name)
	if err != nil {
		return err
	}
	return asNamed(f.making(guest, func() error { return f.fs.WriteFile(guest, data, perm) }), name)
}

// making makes a file, and gives it to the programs' user if it is new.
func (f *FS) making(guest string, makes func() error) error {
	_, err := f.fs.Stat(guest)
	isNew := errors.Is(err, fs.ErrNotExist)
	if err := makes(); err != nil || !isNew || strings.HasPrefix(guest, winPath{drive: 'z'}.guestName()) {
		return err
	}
	return f.m.own(context.Background(), []string{"/" + guest})
}

// Mkdir makes a directory.
func (f *FS) Mkdir(name string, perm fs.FileMode) error {
	guest, err := f.guestName("mkdir", name)
	if err != nil {
		return err
	}
	return asNamed(f.making(guest, func() error { return f.fs.Mkdir(guest, perm) }), name)
}

// Remove removes a file or an empty directory.
func (f *FS) Remove(name string) error {
	guest, err := f.guestName("remove", name)
	if err != nil {
		return err
	}
	return asNamed(f.fs.Remove(guest), name)
}

// Rename renames a file or directory.
func (f *FS) Rename(oldname, newname string) error {
	from, to, err := f.guestNames("rename", oldname, newname)
	if err != nil {
		return err
	}
	return asNamed(f.fs.Rename(from, to), oldname)
}

// Link makes newname a hard link to oldname.
func (f *FS) Link(oldname, newname string) error {
	from, to, err := f.guestNames("link", oldname, newname)
	if err != nil {
		return err
	}
	return asNamed(f.fs.Link(from, to), newname)
}

func (f *FS) guestNames(op, oldname, newname string) (from, to string, err error) {
	if from, err = f.guestName(op, oldname); err != nil {
		return "", "", err
	}
	to, err = f.guestName(op, newname)
	return from, to, err
}

// Chmod changes a file's mode. A Windows program sees a file that its owner may
// not write as read-only.
func (f *FS) Chmod(name string, mode fs.FileMode) error {
	guest, err := f.guestName("chmod", name)
	if err != nil {
		return err
	}
	return asNamed(f.fs.Chmod(guest, mode), name)
}

// Chtimes changes a file's access and modification times.
func (f *FS) Chtimes(name string, atime, mtime time.Time) error {
	guest, err := f.guestName("chtimes", name)
	if err != nil {
		return err
	}
	return asNamed(f.fs.Chtimes(guest, atime, mtime), name)
}
