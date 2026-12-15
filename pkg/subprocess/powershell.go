package subprocess

import (
	"os"
	"path/filepath"
	"strings"
)

var powerShellBaseArguments = []string{
	"-NoProfile",
	"-NoLogo",
	"-NonInteractive",
	"-ExecutionPolicy",
	"Bypass",
}

// PowerShellPath returns the Windows PowerShell 5.1 executable path.
func PowerShellPath() string {
	return filepath.Join(os.Getenv("WINDIR"), "system32", "WindowsPowershell", "v1.0", "powershell.exe")
}

// PowerShellFileArguments returns the standard arguments for a script file.
func PowerShellFileArguments(path string) []string {
	args := append([]string(nil), powerShellBaseArguments...)
	return append(args, "-File", path)
}

// PowerShellCommandArguments returns the standard arguments for a command.
func PowerShellCommandArguments(command string) []string {
	args := append([]string(nil), powerShellBaseArguments...)
	return append(args, "-Command", command)
}

// PowerShellSingleQuote renders a value as a PowerShell single-quoted string
// literal. Single quotes inside the value are doubled, which is how PowerShell
// escapes them, so the value cannot terminate the literal early and the rest of
// the command keeps its intended meaning. PowerShell does not expand variables
// or subexpressions inside single-quoted strings, so the result is always
// treated as a literal.
//
// Use this whenever a catalog supplied value (display name, path, and so on) is
// interpolated into a command built for PowerShellCommandArguments.
func PowerShellSingleQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}
