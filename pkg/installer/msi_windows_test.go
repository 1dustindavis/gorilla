//go:build windows

package installer

import (
	"os/exec"
	"testing"
)

func TestQuoteMSIProperties(t *testing.T) {
	cmd := exec.Command(`C:\Windows\System32\msiexec.exe`, "/i", `C:\Cache Files\a=b.msi`, "/qn", "/norestart",
		`INSTALLDIR=C:\Program Files (x86)\Example App\`, `OTHER=a b=c`, `SIMPLE=1`, `EMPTY=`, `LABEL=He said "hello"`)
	quoteMSIProperties(cmd)
	want := `C:\Windows\System32\msiexec.exe /i "C:\Cache Files\a=b.msi" /qn /norestart ` +
		`INSTALLDIR="C:\Program Files (x86)\Example App\" OTHER="a b=c" SIMPLE=1 EMPTY="" LABEL="He said ""hello"""`
	if got := cmd.SysProcAttr.CmdLine; got != want {
		t.Fatalf("msiexec command line = %q, want %q", got, want)
	}
}
