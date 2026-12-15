package condition

import (
	"strings"
	"testing"

	"github.com/1dustindavis/gorilla/pkg/facts"
)

func TestWindowsAssignments(t *testing.T) {
	s := facts.Snapshot{
		OS:       facts.OS{Build: 26100, ProductType: "workstation"},
		Hardware: facts.Hardware{InstalledMemoryBytes: 32 << 30, MemoryBytes: 31 << 30},
		System:   facts.System{JoinStatus: "workgroup"},
		Gorilla:  facts.Gorilla{Version: "2.32.0"},
	}
	for _, source := range []string{
		`os.product_type == "workstation" && os.build >= 26100`,
		`os.product_type == "workstation" && os.build >= 26100 && hardware.installed_memory_bytes >= 32 * 1024 * 1024 * 1024`,
		`hardware.installed_memory_bytes >= 32 * 1024 * 1024 * 1024`,
		`system.join_status == "workgroup" && gorilla.version == "2.32.0"`,
	} {
		p, err := Compile(source)
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := p.Match(s); err != nil || !ok {
			t.Fatalf("%s: %v %v", source, ok, err)
		}
		if ok, err := p.Match(facts.Snapshot{OS: facts.OS{Build: 26100, ProductType: "server"}}); err != nil || ok {
			t.Fatalf("unexpected server result for %s: %v %v", source, ok, err)
		}
	}
}

func TestProfile(t *testing.T) {
	s := facts.Snapshot{OS: facts.OS{Build: 26100}, Custom: map[string]any{"rings": []any{"stable", "vpn"}}}
	for source, want := range map[string]bool{`os.build >= 26100 && "vpn" in custom.rings`: true, `"missing" in custom && custom.missing > 0`: false, `custom.missing == "x"`: false, `hardware.memory_bytes >= 16 * 1024 * 1024 * 1024`: false, `os.platform in ["windows","linux"]`: false} {
		p, err := Compile(source)
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		got, err := p.Match(s)
		if err != nil || got != want {
			t.Errorf("%s: %v %v", source, got, err)
		}
	}
	for _, bad := range []string{"", "os.buid == 1", "os.build", "os.build ==", `os.build >= "26100"`, "now() == now()", "1 in 1..10000000", "all(custom.rings, {true})", strings.Repeat(" ", 4097) + "true"} {
		if _, err := Compile(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	p, err := Compile("custom.missing > 1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Match(s); err == nil {
		t.Fatal("expected runtime type error")
	}
}
