//go:build windows

package download

import (
	"net/url"
	"testing"
)

func TestFileURLPathWindows(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{
			name:  "documented drive URL",
			value: "file://C:/Program%20Files/Gorilla/catalog.yaml",
			want:  `C:\Program Files\Gorilla\catalog.yaml`,
		},
		{
			name:  "standard drive URL",
			value: "file:///D:/Gorilla/catalog.yaml",
			want:  `D:\Gorilla\catalog.yaml`,
		},
		{
			name:  "localhost drive URL",
			value: "file://localhost/C:/Gorilla/catalog.yaml",
			want:  `C:\Gorilla\catalog.yaml`,
		},
		{
			name:  "UNC URL",
			value: "file://server/share/Gorilla/catalog.yaml",
			want:  `\\server\share\Gorilla\catalog.yaml`,
		},
		{
			name:  "UNC path URL",
			value: "file:////server/share/Gorilla/catalog.yaml",
			want:  `\\server\share\Gorilla\catalog.yaml`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			value, err := url.Parse(test.value)
			if err != nil {
				t.Fatal(err)
			}
			got, err := fileURLPath(value)
			if err != nil {
				t.Fatalf("fileURLPath(%q) returned an error: %v", test.value, err)
			}
			if got != test.want {
				t.Fatalf("fileURLPath(%q) = %q, want %q", test.value, got, test.want)
			}
		})
	}
}

func TestFileURLPathWindowsRejectsInvalidValues(t *testing.T) {
	tests := []string{
		"file://user@server/share/catalog.yaml",
		"file:///repository/catalog.yaml",
		"file://server/",
	}

	for _, raw := range tests {
		t.Run(raw, func(t *testing.T) {
			value, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fileURLPath(value); err == nil {
				t.Fatalf("fileURLPath(%q) returned no error", raw)
			}
		})
	}
}
