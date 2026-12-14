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
}
