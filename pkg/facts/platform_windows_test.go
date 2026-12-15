package facts

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestCustomACL(t *testing.T) {
	for descriptor, ok := range map[string]bool{
		"O:SYD:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;BU)": true,
		"O:SYD:P(A;;FW;;;BU)":                         false,
		"O:BUD:P(A;;FA;;;SY)":                         false,
		"O:SYD:(A;;FA;;;SY)":                          false,
		"O:SYD:P(A;;WD;;;AU)":                         false,
	} {
		sd, err := windows.SecurityDescriptorFromString(descriptor)
		if err != nil {
			t.Fatal(err)
		}
		if (checkProtection(sd, true) == nil) != ok {
			t.Errorf("unexpected result %s", descriptor)
		}
	}
}
func TestWindowsFacts(t *testing.T) {
	s, err := Collect(t.TempDir())
	if err != nil || s.OS.Build == 0 || s.Hardware.MemoryBytes == 0 || s.System.Hostname == "" {
		t.Fatalf("invalid Windows facts: %v", err)
	}
	if s.OS.Major == 0 || s.OS.ProductType == "" || s.Hardware.LogicalProcessors < 1 || s.System.JoinStatus == "" || s.Gorilla.Version == "" {
		t.Fatal("missing Windows or Gorilla facts")
	}
	if s.System.DomainJoined != (s.System.JoinStatus == "domain") {
		t.Fatal("inconsistent domain join status")
	}
}

func TestProductType(t *testing.T) {
	for code, want := range map[byte]string{1: "workstation", 2: "domain_controller", 3: "server", 255: "unknown"} {
		if got := productType(code); got != want {
			t.Errorf("productType(%d) = %q, want %q", code, got, want)
		}
	}
}

func BenchmarkCollect(b *testing.B) {
	dir := b.TempDir()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Collect(dir); err != nil {
			b.Fatal(err)
		}
	}
}
