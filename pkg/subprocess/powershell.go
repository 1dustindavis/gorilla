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

// powerShellSingleQuoteRunes are the characters PowerShell's tokenizer accepts
// as single-quote delimiters. Besides the ASCII apostrophe the parser also
// honours the curly ("smart") quotes, and a literal opened with one of them can
// be closed by any of the others. Keep this in sync with IsSingleQuote in the
// PowerShell parser.
var powerShellSingleQuoteRunes = [...]rune{
	'\'',     // U+0027 apostrophe
	'\u2018', // left single quotation mark
	'\u2019', // right single quotation mark
	'\u201a', // single low-9 quotation mark
	'\u201b', // single high-reversed-9 quotation mark
}

// isPowerShellSingleQuote reports whether r closes a single-quoted literal.
func isPowerShellSingleQuote(r rune) bool {
	for _, quote := range powerShellSingleQuoteRunes {
		if r == quote {
			return true
		}
	}
	return false
}

// PowerShellSingleQuote renders a value as a PowerShell single-quoted string
// literal. Quote characters inside the value are doubled, which is how
// PowerShell escapes them, so the value cannot terminate the literal early and
// the rest of the command keeps its intended meaning. PowerShell does not
// expand variables or subexpressions inside single-quoted strings, so the
// result is always treated as a literal.
//
// PowerShell does not only treat the ASCII apostrophe as a delimiter: its
// tokenizer also accepts the curly quotes U+2018, U+2019, U+201A and U+201B,
// and it does not require the closing quote to match the opening one. Doubling
// only the ASCII apostrophe would therefore still let a display name such as
// "Bob\u2019s Editor" close the literal. Every delimiter is doubled with itself,
// which the parser unescapes back to that same character.
//
// Use this whenever a catalog supplied value (display name, path, and so on) is
// interpolated into a command built for PowerShellCommandArguments.
func PowerShellSingleQuote(value string) string {
	var builder strings.Builder
	builder.Grow(len(value) + 2)
	builder.WriteByte('\'')
	for _, r := range value {
		builder.WriteRune(r)
		if isPowerShellSingleQuote(r) {
			builder.WriteRune(r)
		}
	}
	builder.WriteByte('\'')
	return builder.String()
}
