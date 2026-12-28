package collection

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
)

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverHubAndMultiSourceLayouts(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "manifest.json"), `{
  "source": {"title": "Hub", "recommendedSources": ["./beta/manifest.json", "./alpha/manifest.json"]},
  "stories": []
}`)
	writeTestFile(t, filepath.Join(root, "alpha", "manifest.json"), `{"stories":[]}`)
	writeTestFile(t, filepath.Join(root, "beta", "manifest.json"), `{"stories":[]}`)
	writeTestFile(t, filepath.Join(root, "gamma", "manifest.json"), `{"stories":[]}`)
	writeTestFile(t, filepath.Join(root, ".hidden", "manifest.json"), `{"stories":[]}`)
	writeTestFile(t, filepath.Join(root, "notes", "readme.txt"), "notes")

	layout, err := Discover(root)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if !layout.Multi || !layout.Hub {
		t.Fatalf("layout = %+v", layout)
	}
	// Hub references come first in manifest order, then any remaining immediate
	// sub-source directories.
	if want := []string{"beta", "alpha", "gamma"}; !reflect.DeepEqual(layout.Names, want) {
		t.Errorf("names = %v, want %v", layout.Names, want)
	}

	// Multi-source root without a hub manifest.
	plainMulti := t.TempDir()
	writeTestFile(t, filepath.Join(plainMulti, "one", "manifest.json"), `{"stories":[]}`)
	writeTestFile(t, filepath.Join(plainMulti, "two", "manifest.json"), `{"stories":[]}`)
	layout, err = Discover(plainMulti)
	if err != nil {
		t.Fatal(err)
	}
	if !layout.Multi || layout.Hub || !reflect.DeepEqual(layout.Names, []string{"one", "two"}) {
		t.Errorf("plain multi layout = %+v", layout)
	}

	// A normal root manifest with unrelated sub-manifests stays single-source.
	single := t.TempDir()
	writeTestFile(t, filepath.Join(single, "manifest.json"), `{"source":{"title":"Single"},"stories":[]}`)
	writeTestFile(t, filepath.Join(single, "nested", "manifest.json"), `{"stories":[]}`)
	layout, err = Discover(single)
	if err != nil {
		t.Fatal(err)
	}
	if layout.Multi || layout.Hub || len(layout.Names) != 0 {
		t.Errorf("single layout = %+v", layout)
	}
}

func TestDiscoverEncryptedHubLayout(t *testing.T) {
	root := t.TempDir()
	env, err := envelope.Encrypt("pass", []byte(`{"source":{"title":"Hub"},"stories":[]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := env.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "manifest.json"), string(raw))
	writeTestFile(t, filepath.Join(root, "alpha", "manifest.json"), `{"stories":[]}`)

	layout, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if !layout.Multi || !layout.Hub || !reflect.DeepEqual(layout.Names, []string{"alpha"}) {
		t.Errorf("encrypted hub layout = %+v", layout)
	}
}

func TestDiscoverErrors(t *testing.T) {
	if _, err := Discover(t.TempDir()); err == nil {
		t.Fatal("expected error for an empty directory")
	}
	missing := filepath.Join(t.TempDir(), "missing")
	if _, err := Discover(missing); err == nil {
		t.Fatal("expected error for a missing directory")
	}
}
