// Package inner is tested on Windows by go test -exec.
package inner

import "runtime"

// System is the system the package runs on.
func System() string { return runtime.GOOS }
