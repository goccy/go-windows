package windows

import (
	"context"
	"io"

	linux "github.com/goccy/go-linux"
)

// Snapshot is a machine saved at one moment: its memory, which holds every file
// it keeps in memory and Wine's own processes. Restore continues it in a new
// machine, any number of times; each goes its own way. A machine restored after
// a program has run starts the next one sooner than a new machine.
//
// What lies outside the machine is not in it: mounts are what Restore's Config
// names, connections are reset, and the programs that Exec or a Cmd were
// running end.
type Snapshot = linux.Snapshot

// ReadSnapshot reads what a Snapshot's WriteTo wrote.
func ReadSnapshot(r io.Reader) (*Snapshot, error) { return linux.ReadSnapshot(r) }

// Snapshot saves the machine and lets it run on.
func (m *Machine) Snapshot(ctx context.Context) (*Snapshot, error) { return m.vm.Snapshot(ctx) }

// Restore boots a machine that continues a Snapshot. The Config is the new
// machine's own, except that Architecture must be the saved machine's, that
// Limits.MemoryBytes must be zero or the saved machine's, and that Network may
// allow something only if the saved machine had a network.
func Restore(s *Snapshot, config Config) (*Machine, error) {
	c, err := config.linuxConfig()
	if err != nil {
		return nil, err
	}
	vm, err := linux.Restore(s, c)
	if err != nil {
		return nil, err
	}
	return newMachine(vm, config)
}
