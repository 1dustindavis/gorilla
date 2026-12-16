//go:build windows

package subprocess

import (
	"encoding/base64"
	"os"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf16"
)

// TestPowerShellSingleQuoteRoundTripsThroughPowerShell feeds quoted values to a
// real powershell.exe and checks that what comes back is exactly what went in.
// The unit tests assert the escaping shape; this one asserts the parser agrees,
// which is the part that actually matters for the curly quote delimiters.
//
// The value is echoed back base64 encoded so the comparison cannot be confused
// by console code page translation of the non-ASCII characters.
func TestPowerShellSingleQuoteRoundTripsThroughPowerShell(t *testing.T) {
	powerShell := PowerShellPath()
	if _, err := os.Stat(powerShell); err != nil {
		t.Skipf("powershell.exe not available: %v", err)
	}

	cases := []struct {
		name  string
		value string
	}{
		{"plain value", "Gorilla.Test.App"},
		{"spaces are kept", "Contoso Video Editor"},
		{"windows path", `C:\ProgramData\gorilla\cache\app.msix`},
		{"ascii quote", "Bob's Editor"},
		{"repeated ascii quotes", "a'b'c"},
		{"left curly quote", "Bob\u2018s Editor"},
		{"right curly quote", "Bob\u2019s Editor"},
		{"low-9 quote", "Bob\u201as Editor"},
		{"high-reversed-9 quote", "Bob\u201bs Editor"},
		{"mixed quote styles", "a'b\u2018c\u2019d\u201ae\u201bf"},
		{"injection attempt stays literal", "app'; Write-Output pwned; #"},
		{"curly injection attempt stays literal", "app\u2019; Write-Output pwned; #"},
		{"subexpression stays literal", "$(Write-Output pwned)"},
		{"variable stays literal", "$env:USERNAME"},
		{"backtick stays literal", "tab`there"},
		{"non-quote unicode", "Caf\u00e9 \u65e5\u672c\u8a9e"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			// $v is assigned the quoted literal, so PowerShell parses exactly the
			// text the helper produced. Anything that escaped the literal would
			// either change the output or break the command.
			command := "$v = " + PowerShellSingleQuote(tt.value) +
				"; [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($v))"

			output, err := exec.Command(powerShell, PowerShellCommandArguments(command)...).Output()
			if err != nil {
				t.Fatalf("powershell failed for %q: %v", tt.value, err)
			}

			got, err := decodeUTF16Base64(strings.TrimSpace(string(output)))
			if err != nil {
				t.Fatalf("decoding output for %q: %v", tt.value, err)
			}
			if got != tt.value {
				t.Fatalf("round trip = %q, want %q (command was %s)", got, tt.value, command)
			}
		})
	}
}

// TestPowerShellSingleQuoteKeepsOneArgument checks the quoted value stays a
// single argument and is not reparsed into extra statements or arguments.
func TestPowerShellSingleQuoteKeepsOneArgument(t *testing.T) {
	powerShell := PowerShellPath()
	if _, err := os.Stat(powerShell); err != nil {
		t.Skipf("powershell.exe not available: %v", err)
	}

	for _, value := range []string{
		"Bob's Editor",
		"Bob\u2019s Editor",
		"app'; Write-Output pwned; #",
		"app\u2019; Write-Output pwned; #",
	} {
		// Write-Output of a one element array must print exactly one line. If the
		// literal were closed early the injected Write-Output would add another.
		command := "$a = @(" + PowerShellSingleQuote(value) + "); Write-Output $a.Count"

		output, err := exec.Command(powerShell, PowerShellCommandArguments(command)...).Output()
		if err != nil {
			t.Fatalf("powershell failed for %q: %v", value, err)
		}
		if got := strings.TrimSpace(string(output)); got != "1" {
			t.Fatalf("value %q produced %s elements, want 1 (command was %s)", value, got, command)
		}
	}
}

// decodeUTF16Base64 decodes the little endian UTF-16 base64 blob PowerShell
// emits back into a Go string.
func decodeUTF16Base64(encoded string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		units = append(units, uint16(raw[i])|uint16(raw[i+1])<<8)
	}
	return string(utf16.Decode(units)), nil
}
