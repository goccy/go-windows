package windows

import (
	"context"
	"errors"
	"io"

	linux "github.com/goccy/go-linux"
)

// CopyError is a copy the machine's end failed: CopyTo or CopyFrom.
type CopyError = linux.CopyError

// CopyTo unpacks a tar archive into a directory of the machine, an absolute
// Windows path, which is made if it is missing. The files belong to the user the
// programs run as, whatever owners the archive has for them.
func (m *Machine) CopyTo(ctx context.Context, dir string, archive io.Reader) error {
	var made []string
	owned := false
	guest, err := m.locate(ctx, dir, func(p winPath, fsys *linux.FS) (err error) {
		owned = p.isOwned()
		made, err = p.missing(fsys)
		return err
	})
	if err != nil {
		return err
	}
	if !owned {
		return copyOf(m.vm.CopyTo(ctx, guest, archive), dir)
	}
	// The archive's names are read as it goes by.
	names := make(chan []string, 1)
	r, w := io.Pipe()
	go func() {
		names <- archived(guest, r)
		io.Copy(io.Discard, r) //nolint:errcheck // a pipe's end is no failure
	}()
	err = copyOf(m.vm.CopyTo(ctx, guest, io.TeeReader(archive, w)), dir)
	w.Close() //nolint:errcheck // it is always nil
	return errors.Join(err, m.own(ctx, append(made, <-names...)))
}

// CopyFrom writes a file of the machine, or a directory with all that is in it,
// as a tar archive. The path is an absolute Windows path. The archive has the
// file under its own name, without the directories that lead to it.
func (m *Machine) CopyFrom(ctx context.Context, name string, archive io.Writer) error {
	guest, err := m.guestPath(ctx, name)
	if err != nil {
		return err
	}
	return copyOf(m.vm.CopyFrom(ctx, guest, archive), name)
}

// copyOf gives the error of a copy the path that was asked for.
func copyOf(err error, path string) error {
	var failed *CopyError
	if errors.As(err, &failed) {
		return &CopyError{Path: path, Said: failed.Said, Err: failed.Err}
	}
	return err
}
