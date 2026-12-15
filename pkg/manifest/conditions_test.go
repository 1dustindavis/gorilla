package manifest

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/config"
	"github.com/1dustindavis/gorilla/pkg/facts"
)

func TestResolveConditionalGraph(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "service-manifest.yaml")
	if err := os.WriteFile(path, []byte("managed_installs: [Keep, Gone]"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Configuration{Manifest: "root", AppDataPath: dir, LocalManifests: []string{path}, CheckOnly: true}
	old := downloadGet
	t.Cleanup(func() { downloadGet = old })
	var calls []string
	downloadGet = func(url string) ([]byte, error) {
		calls = append(calls, url)
		switch url {
		case "manifests/root.yaml":
			return []byte(`managed_installs: [Base]
included_manifests: [a]
conditional_items:
- condition: 'os.build >= 26100'
  managed_installs: [VPN, Base]
  included_manifests: [b, a]
  managed_updates: [Update]
- condition: 'os.build == 0'
  included_manifests: [never]
  optional_installs: [Gone]
- condition: 'os.build > 0'
  managed_installs: [Tools]
  managed_uninstalls: [Old]`), nil
		case "manifests/a.yaml":
			return []byte("name: a"), nil
		case "manifests/b.yaml":
			return []byte(`conditional_items:
- condition: 'os.build > 0'
  included_manifests: [root]
  optional_installs: [Keep]`), nil
		default:
			t.Fatalf("unexpected %s", url)
			return nil, nil
		}
	}
	count := 0
	var trace Trace
	docs, _, err := get(cfg, &resolver{trace: &trace, collect: func() (facts.Snapshot, error) { count++; return facts.Snapshot{OS: facts.OS{Build: 26100}}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(trace.Manifests, []string{"root", "a", "b"}) || !reflect.DeepEqual(trace.LocalManifests, []string{path}) ||
		!reflect.DeepEqual(trace.Conditions, []ConditionResult{{"root", 1, 4, "matched"}, {"root", 2, 8, "unmatched"}, {"root", 3, 11, "matched"}, {"b", 1, 2, "matched"}}) {
		t.Fatalf("trace: %+v", trace)
	}
	if count != 1 || len(docs) != 4 || strings.Join(calls, ",") != "manifests/root.yaml,manifests/a.yaml,manifests/b.yaml" {
		t.Fatalf("%d %v %+v", count, calls, docs)
	}
	if !reflect.DeepEqual(docs[0].Installs, []string{"Base", "VPN", "Base", "Tools"}) || len(docs[0].Updates) != 1 || len(docs[0].Uninstalls) != 1 || !reflect.DeepEqual(docs[3].Installs, []string{"Keep"}) {
		t.Fatalf("%+v", docs)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "Gone") {
		t.Fatal("preview modified selection")
	}
}

func TestRejectInvalidBlocks(t *testing.T) {
	for _, bad := range []string{"{}", "[null]", "[{condition: true}]", "[{condition: 'os.buid == 1'}]", "[{condition: 'false', catalogs: [test]}]", "[{condition: 'true', conditional_items: []}]", "[{condition: 'true', managed_updates: [null]}]", "[{condition: 'true', condition: 'false'}]"} {
		if _, err := AllBranches("origin", []byte("conditional_items: "+bad)); err == nil || !strings.Contains(err.Error(), "origin") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestTraceConditionFailures(t *testing.T) {
	for _, tc := range []struct{ block, outcome string }{
		{"condition: false", "invalid_block"},
		{"condition: 'os.private == 1'", "compile_failed"},
		{"condition: 'true'", "facts_failed"},
		{"condition: 'custom.private > 1'", "evaluation_failed"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			var trace Trace
			r := resolver{trace: &trace, collect: func() (facts.Snapshot, error) {
				if tc.outcome == "facts_failed" {
					return facts.Snapshot{}, errors.New("private details")
				}
				return facts.Snapshot{Custom: map[string]any{"private": "private value"}}, nil
			}}
			if _, err := r.parse("main", []byte("conditional_items:\n- "+tc.block), false); err == nil {
				t.Fatal("expected failure")
			}
			data, err := json.Marshal(trace)
			if err != nil || strings.Contains(string(data), "private") || !reflect.DeepEqual(trace.Conditions, []ConditionResult{{"main", 1, 2, tc.outcome}}) {
				t.Fatalf("trace: %s, %v", data, err)
			}
		})
	}
}
