package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func noWarn(string, ...any) {}

func TestSourceEnvSuffix(t *testing.T) {
	cases := map[string]string{
		"alpha":         "ALPHA",
		"daily-example": "DAILY_EXAMPLE",
		"Site 2":        "SITE_2",
		"a.b":           "A_B",
	}
	for input, want := range cases {
		if got := sourceEnvSuffix(input); got != want {
			t.Errorf("sourceEnvSuffix(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestResolveKeySetSingleSourceEnv(t *testing.T) {
	t.Setenv("ONKIT_TEST_SINGLE_KEY", "single-secret")
	pass, perSource, err := resolveKeySet(keyFlags{env: "ONKIT_TEST_SINGLE_KEY"}, nil, true, strings.NewReader(""), noWarn)
	if err != nil || pass != "single-secret" || perSource != nil {
		t.Fatalf("pass=%q perSource=%v err=%v", pass, perSource, err)
	}
}

func TestResolveKeySetMultipleFlags(t *testing.T) {
	t.Setenv("ONKIT_TEST_KEY_ONE", "a")
	_, _, err := resolveKeySet(keyFlags{env: "ONKIT_TEST_KEY_ONE", key: "b"}, nil, true, strings.NewReader(""), noWarn)
	if err == nil || !strings.Contains(err.Error(), "only one") {
		t.Fatalf("expected multiple-flag error, got %v", err)
	}
}

func TestResolveKeySetMultiEnvOverrides(t *testing.T) {
	t.Setenv("ONKIT_MULTI_KEY", "shared-secret")
	t.Setenv("ONKIT_MULTI_KEY_BETA_SOURCE", "beta-secret")
	pass, perSource, err := resolveKeySet(keyFlags{env: "ONKIT_MULTI_KEY"}, []string{"alpha", "beta-source"}, true, strings.NewReader(""), noWarn)
	if err != nil {
		t.Fatalf("resolveKeySet: %v", err)
	}
	if pass != "shared-secret" {
		t.Errorf("default pass = %q", pass)
	}
	want := map[string]string{"beta-source": "beta-secret"}
	if !reflect.DeepEqual(perSource, want) {
		t.Errorf("perSource = %v, want %v", perSource, want)
	}
}

func TestResolveKeySetMultiEnvPerSourceOnly(t *testing.T) {
	t.Setenv("ONKIT_PERSRC_KEY_ALPHA", "alpha-secret")
	t.Setenv("ONKIT_PERSRC_KEY_BETA", "beta-secret")
	pass, perSource, err := resolveKeySet(keyFlags{env: "ONKIT_PERSRC_KEY"}, []string{"alpha", "beta"}, true, strings.NewReader(""), noWarn)
	if err != nil {
		t.Fatalf("resolveKeySet: %v", err)
	}
	if pass != "" {
		t.Errorf("default pass = %q, want empty", pass)
	}
	want := map[string]string{"alpha": "alpha-secret", "beta": "beta-secret"}
	if !reflect.DeepEqual(perSource, want) {
		t.Errorf("perSource = %v, want %v", perSource, want)
	}
}

func TestResolveKeySetMultiEnvMissing(t *testing.T) {
	t.Setenv("ONKIT_MISSING_KEY_ALPHA", "alpha-secret")
	_, _, err := resolveKeySet(keyFlags{env: "ONKIT_MISSING_KEY"}, []string{"alpha", "beta"}, true, strings.NewReader(""), noWarn)
	if err == nil || !strings.Contains(err.Error(), "ONKIT_MISSING_KEY_BETA") {
		t.Fatalf("expected missing beta env error, got %v", err)
	}

	// When a passphrase is not required, partial resolution is allowed.
	pass, perSource, err := resolveKeySet(keyFlags{env: "ONKIT_MISSING_KEY"}, []string{"alpha", "beta"}, false, strings.NewReader(""), noWarn)
	if err != nil {
		t.Fatalf("optional resolveKeySet: %v", err)
	}
	if pass != "" || !reflect.DeepEqual(perSource, map[string]string{"alpha": "alpha-secret"}) {
		t.Errorf("pass=%q perSource=%v", pass, perSource)
	}

	// No variables at all is an error when the flag was explicitly set.
	_, _, err = resolveKeySet(keyFlags{env: "ONKIT_COMPLETELY_UNSET_KEY"}, []string{"alpha"}, true, strings.NewReader(""), noWarn)
	if err == nil || !strings.Contains(err.Error(), "ONKIT_COMPLETELY_UNSET_KEY") {
		t.Fatalf("expected unset env error, got %v", err)
	}
}

func TestResolveKeySetMultiKeyFileDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alpha"), []byte("alpha-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "beta"), []byte("beta-secret\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pass, perSource, err := resolveKeySet(keyFlags{file: dir}, []string{"alpha", "beta"}, true, strings.NewReader(""), noWarn)
	if err != nil {
		t.Fatalf("resolveKeySet: %v", err)
	}
	if pass != "" {
		t.Errorf("default pass = %q", pass)
	}
	want := map[string]string{"alpha": "alpha-secret", "beta": "beta-secret"}
	if !reflect.DeepEqual(perSource, want) {
		t.Errorf("perSource = %v, want %v", perSource, want)
	}

	// A missing per-source file is an error when required, tolerated otherwise.
	dir2 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir2, "alpha"), []byte("alpha-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := resolveKeySet(keyFlags{file: dir2}, []string{"alpha", "beta"}, true, strings.NewReader(""), noWarn); err == nil || !strings.Contains(err.Error(), "beta") {
		t.Fatalf("expected missing beta key file error, got %v", err)
	}
	_, perSource, err = resolveKeySet(keyFlags{file: dir2}, []string{"alpha", "beta"}, false, strings.NewReader(""), noWarn)
	if err != nil || !reflect.DeepEqual(perSource, map[string]string{"alpha": "alpha-secret"}) {
		t.Fatalf("optional dir: perSource=%v err=%v", perSource, err)
	}

	// A directory is rejected for single-source key resolution.
	if _, _, err := resolveKeySet(keyFlags{file: dir}, nil, true, strings.NewReader(""), noWarn); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("expected directory error, got %v", err)
	}
}

func TestResolveKeySetSharedFileStdinAndKey(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key.txt")
	if err := os.WriteFile(keyFile, []byte("file-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A shared file applies to every sub-source as the default passphrase.
	pass, perSource, err := resolveKeySet(keyFlags{file: keyFile}, []string{"alpha", "beta"}, true, strings.NewReader(""), noWarn)
	if err != nil || pass != "file-secret" || perSource != nil {
		t.Fatalf("shared file: pass=%q perSource=%v err=%v", pass, perSource, err)
	}

	pass, _, err = resolveKeySet(keyFlags{stdin: true}, []string{"alpha", "beta"}, true, strings.NewReader("stdin-secret\r\n"), noWarn)
	if err != nil || pass != "stdin-secret" {
		t.Fatalf("stdin: pass=%q err=%v", pass, err)
	}

	warned := false
	pass, _, err = resolveKeySet(keyFlags{key: "inline-secret"}, nil, true, strings.NewReader(""), func(string, ...any) { warned = true })
	if err != nil || pass != "inline-secret" || !warned {
		t.Fatalf("key flag: pass=%q warned=%v err=%v", pass, warned, err)
	}

	// No key flags: empty when optional, error when required.
	pass, perSource, err = resolveKeySet(keyFlags{}, nil, false, strings.NewReader(""), noWarn)
	if err != nil || pass != "" || perSource != nil {
		t.Fatalf("optional empty: pass=%q perSource=%v err=%v", pass, perSource, err)
	}
	if _, _, err := resolveKeySet(keyFlags{}, nil, true, strings.NewReader(""), noWarn); err == nil {
		t.Fatal("expected required-passphrase error")
	}
}
