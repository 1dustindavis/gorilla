package admin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConditionalRoots(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, "manifests")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.yaml"), []byte(`conditional_items:
- condition: 'false'
  managed_installs: [A]
  managed_uninstalls: [B]
  optional_installs: [C]
  managed_updates: [D]
  included_manifests: [missing]`), 0600); err != nil {
		t.Fatal(err)
	}
	docs, err := loadRepositoryManifests(repo)
	if err != nil || strings.Join(repositoryManifestRoots(docs), "") != "ABCD" {
		t.Fatalf("%v %v", docs, err)
	}
	if err := Validate(repo); err == nil || !strings.Contains(err.Error(), "missing included manifest") {
		t.Fatal(err)
	}
}
