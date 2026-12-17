//go:build windows

package installer

import (
	"os/exec"
	"testing"
)

func TestQuoteMSIProperties(t *testing.T) {
	const exe = `C:\Windows\System32\msiexec.exe`
	const pkg = `C:\Cache Files\a=b.msi`
	const code = "{4BB76213-C480-4B66-BB00-5D66FC791F09}"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"install", []string{"/i", pkg, "/qn", "/norestart"}, `/i "C:\Cache Files\a=b.msi" /qn /norestart`},
		{"switches", []string{"/L=1033", "/S"}, `/L=1033 /S`},
		{"transform", []string{"TRANSFORMS=site.mst"}, "TRANSFORMS=site.mst"},
		{"simple properties", []string{"ALLUSERS=1", "REBOOT=ReallySuppress"}, "ALLUSERS=1 REBOOT=ReallySuppress"},
		{"log path", []string{"/l*v", `C:\Temp Files\setup.log`}, `/l*v "C:\Temp Files\setup.log"`},
		{"uninstall by file", []string{"/x", pkg, "/qn", "/norestart"}, `/x "C:\Cache Files\a=b.msi" /qn /norestart`},
		{"uninstall by product code", []string{"/x", code, "/qn", "/norestart"}, "/x " + code + " /qn /norestart"},
		{"mixed properties", []string{`INSTALLDIR=C:\Program Files (x86)\Example App\`, "OTHER=a b=c", "SIMPLE=1"},
			`INSTALLDIR="C:\Program Files (x86)\Example App\" OTHER="a b=c" SIMPLE=1`},
		{"empty value", []string{"EMPTY="}, `EMPTY=""`},
		{"tab", []string{"LABEL=a\tb"}, "LABEL=\"a\tb\""},
		{"embedded quotes", []string{`LABEL=He said "hello"`}, `LABEL="He said ""hello"""`},
		{"literal surrounding quotes", []string{`LABEL="already quoted"`}, `LABEL="""already quoted"""`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.Command(exe, tt.args...)
			quoteMSIProperties(cmd)
			want := exe + " " + tt.want
			if got := cmd.SysProcAttr.CmdLine; got != want {
				t.Fatalf("msiexec command line = %q, want %q", got, want)
			}
		})
	}
}
