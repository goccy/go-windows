package main

import (
	"strings"
	"testing"
)

func TestVersion(t *testing.T) {
	out, err := command(t, "version").Output()
	if name, version, _ := strings.Cut(strings.TrimSpace(string(out)), " "); err != nil || name != "gowindows" || version == "" {
		t.Errorf("gowindows version: %q, %v", out, err)
	}
	defer func(was string) { version = was }(version)
	version = "v1.2.3"
	if got := versionOf(); got != "v1.2.3" {
		t.Errorf("the version of a release build: %q", got)
	}
}
