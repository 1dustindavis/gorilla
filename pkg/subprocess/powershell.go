package subprocess

import (
	"os"
	"path/filepath"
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
