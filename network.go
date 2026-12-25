package windows

import linux "github.com/goccy/go-linux"

// The network of a machine is go-linux's.
type (
	// NetworkConfig is the network access of a machine: allow rules and
	// deny rules, built with the package github.com/goccy/go-linux/net. It
	// is deny-by-default.
	NetworkConfig = linux.NetworkConfig
	// Network is a network of machines, which reach each other by their
	// names. Machines of go-linux may be on it too: a Windows program then
	// reaches a server of a Linux image.
	Network = linux.Network
	// PublishedPort is an address of a machine that Publish made reachable
	// from outside it.
	PublishedPort = linux.PublishedPort
)

// Connect puts the machine back on the Network its Config joined, after
// Disconnect or a Config that had it Disconnected.
func (m *Machine) Connect(network *Network) error { return network.Connect(m.vm) }

// Disconnect takes the machine off the Network its Config joined.
func (m *Machine) Disconnect(network *Network) error { return network.Disconnect(m.vm) }
