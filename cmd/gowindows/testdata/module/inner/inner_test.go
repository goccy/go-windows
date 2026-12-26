package inner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystem(t *testing.T) {
	if s := System(); s != "windows" {
		t.Errorf("the system is %s", s)
	}
}

func TestFileAboveThePackage(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "shared.txt"))
	if err != nil || strings.TrimSpace(string(data)) != "of the module" {
		t.Errorf("%q, %v", data, err)
	}
}

func TestTempDir(t *testing.T) {
	name := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
		t.Error(err)
	}
}

func TestFails(t *testing.T) {
	if os.Getenv("FAIL") != "" {
		t.Error("asked to fail")
	}
}
