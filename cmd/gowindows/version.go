package main

import (
	"fmt"
	"runtime/debug"
)

// version is the version a release build gives gowindows
// (-ldflags "-X main.version=v1.2.3"). Without one, gowindows' version is its
// module's, as go install records it.
var version string

// printVersion writes gowindows' version.
func printVersion() int {
	fmt.Println("gowindows", versionOf())
	return 0
}

// versionOf is gowindows' version: the release's, or the module's as the build
// recorded it, or "(devel)" where the build recorded none.
func versionOf() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
