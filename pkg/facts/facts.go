// Package facts provides the data-only environment shared by validation and execution.
package facts

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/version"
	"go.yaml.in/yaml/v4"
)

type Schema struct {
	Version int64 `expr:"schema_version" json:"schema_version" yaml:"schema_version"`
}

type OS struct {
	Major            int64  `expr:"major" json:"major" yaml:"major"`
	Minor            int64  `expr:"minor" json:"minor" yaml:"minor"`
	ProductType      string `expr:"product_type" json:"product_type" yaml:"product_type"`
	EditionID        int64  `expr:"edition_id" json:"edition_id" yaml:"edition_id"`
	DisplayVersion   string `expr:"display_version" json:"display_version" yaml:"display_version"`
	Revision         int64  `expr:"revision" json:"revision" yaml:"revision"`
	InstallationType string `expr:"installation_type" json:"installation_type" yaml:"installation_type"`
	Platform         string `expr:"platform" json:"platform" yaml:"platform"`
	Version          string `expr:"version" json:"version" yaml:"version"`
	Build            int64  `expr:"build" json:"build" yaml:"build"`
	Edition          string `expr:"edition" json:"edition" yaml:"edition"`
}

type Hardware struct {
	Family               string `expr:"family" json:"family" yaml:"family"`
	SKU                  string `expr:"sku" json:"sku" yaml:"sku"`
	BIOSVendor           string `expr:"bios_vendor" json:"bios_vendor" yaml:"bios_vendor"`
	BIOSVersion          string `expr:"bios_version" json:"bios_version" yaml:"bios_version"`
	ChassisType          int64  `expr:"chassis_type" json:"chassis_type" yaml:"chassis_type"`
	LogicalProcessors    int64  `expr:"logical_processors" json:"logical_processors" yaml:"logical_processors"`
	InstalledMemoryBytes int64  `expr:"installed_memory_bytes" json:"installed_memory_bytes" yaml:"installed_memory_bytes"`
	FirmwareType         string `expr:"firmware_type" json:"firmware_type" yaml:"firmware_type"`
	Virtualization       string `expr:"virtualization" json:"virtualization" yaml:"virtualization"`
	Architecture         string `expr:"architecture" json:"architecture" yaml:"architecture"`
	Manufacturer         string `expr:"manufacturer" json:"manufacturer" yaml:"manufacturer"`
	Model                string `expr:"model" json:"model" yaml:"model"`
	Chassis              string `expr:"chassis" json:"chassis" yaml:"chassis"`
	MemoryBytes          int64  `expr:"memory_bytes" json:"memory_bytes" yaml:"memory_bytes"`
}

type System struct {
	Workgroup    string `expr:"workgroup" json:"workgroup" yaml:"workgroup"`
	JoinStatus   string `expr:"join_status" json:"join_status" yaml:"join_status"`
	Locale       string `expr:"locale" json:"locale" yaml:"locale"`
	Hostname     string `expr:"hostname" json:"hostname" yaml:"hostname"`
	DomainJoined bool   `expr:"domain_joined" json:"domain_joined" yaml:"domain_joined"`
	Domain       string `expr:"domain" json:"domain" yaml:"domain"`
}

type Gorilla struct {
	Version string `expr:"version" json:"version" yaml:"version"`
}

type Snapshot struct {
	Gorilla  Gorilla        `expr:"gorilla" json:"gorilla" yaml:"gorilla"`
	Facts    Schema         `expr:"facts" json:"facts" yaml:"facts"`
	OS       OS             `expr:"os" json:"os" yaml:"os"`
	Hardware Hardware       `expr:"hardware" json:"hardware" yaml:"hardware"`
	System   System         `expr:"system" json:"system" yaml:"system"`
	Custom   map[string]any `expr:"custom" json:"custom" yaml:"custom"`
}

func Collect(dir string) (Snapshot, error) {
	s := Snapshot{Facts: Schema{1}, Custom: map[string]any{}}
	s.Gorilla.Version = strings.TrimPrefix(version.Version().Version, "v")
	if err := platform(&s); err != nil {
		return Snapshot{}, fmt.Errorf("collect system facts: %w", err)
	}
	path := filepath.Join(dir, "custom-facts.yaml")
	f, err := openTrusted(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return Snapshot{}, fmt.Errorf("%s: %w", path, err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return Snapshot{}, err
	}
	s.Custom, err = parseCustom(b)
	if err != nil {
		return Snapshot{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func parseCustom(b []byte) (map[string]any, error) {
	if len(b) > 65536 {
		return nil, errors.New("custom facts exceed 64 KiB")
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	var doc yaml.Node
	if dec.Decode(&doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode || dec.Decode(new(yaml.Node)) != io.EOF {
		return nil, errors.New("expected one YAML mapping")
	}
	v, err := value(doc.Content[0], 0)
	if err != nil {
		return nil, err
	}
	return v.(map[string]any), nil
}

func value(n *yaml.Node, depth int) (any, error) {
	invalid := fmt.Errorf("invalid custom fact or limit exceeded at line %d", n.Line)
	if depth > 8 || n.Anchor != "" || len(n.Value) > 4096 {
		return nil, invalid
	}
	switch n.Kind {
	case yaml.MappingNode:
		if n.ShortTag() != "!!map" || len(n.Content) > 512 {
			return nil, invalid
		}
		m := map[string]any{}
		for i := 0; i < len(n.Content); i += 2 {
			k := n.Content[i]
			if _, ok := m[k.Value]; ok || k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" || k.Anchor != "" || len(k.Value) > 4096 {
				return nil, invalid
			}
			v, err := value(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			m[k.Value] = v
		}
		return m, nil
	case yaml.SequenceNode:
		if n.ShortTag() != "!!seq" || len(n.Content) > 256 {
			return nil, invalid
		}
		a := make([]any, len(n.Content))
		for i, c := range n.Content {
			v, err := value(c, depth+1)
			if err != nil {
				return nil, err
			}
			a[i] = v
		}
		return a, nil
	case yaml.ScalarNode:
		switch n.ShortTag() {
		case "!!str":
			return n.Value, nil
		case "!!bool":
			var v bool
			if n.Decode(&v) == nil {
				return v, nil
			}
		case "!!int":
			var v int64
			if n.Decode(&v) == nil {
				return v, nil
			}
		case "!!float":
			var v float64
			if n.Decode(&v) == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && strings.ContainsAny(n.Value, ".eE") {
				return v, nil
			}
		}
	}
	return nil, invalid
}
