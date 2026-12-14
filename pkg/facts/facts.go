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

	"go.yaml.in/yaml/v4"
)

type Schema struct {
	Version int64 `expr:"schema_version" json:"schema_version" yaml:"schema_version"`
}

type OS struct {
	Platform string `expr:"platform" json:"platform" yaml:"platform"`
	Version  string `expr:"version" json:"version" yaml:"version"`
	Build    int64  `expr:"build" json:"build" yaml:"build"`
	Edition  string `expr:"edition" json:"edition" yaml:"edition"`
}

type Hardware struct {
	Architecture string `expr:"architecture" json:"architecture" yaml:"architecture"`
	Manufacturer string `expr:"manufacturer" json:"manufacturer" yaml:"manufacturer"`
	Model        string `expr:"model" json:"model" yaml:"model"`
	Chassis      string `expr:"chassis" json:"chassis" yaml:"chassis"`
	MemoryBytes  int64  `expr:"memory_bytes" json:"memory_bytes" yaml:"memory_bytes"`
}

type System struct {
	Hostname     string `expr:"hostname" json:"hostname" yaml:"hostname"`
	DomainJoined bool   `expr:"domain_joined" json:"domain_joined" yaml:"domain_joined"`
	Domain       string `expr:"domain" json:"domain" yaml:"domain"`
}

type Snapshot struct {
	Facts    Schema         `expr:"facts" json:"facts" yaml:"facts"`
	OS       OS             `expr:"os" json:"os" yaml:"os"`
	Hardware Hardware       `expr:"hardware" json:"hardware" yaml:"hardware"`
	System   System         `expr:"system" json:"system" yaml:"system"`
	Custom   map[string]any `expr:"custom" json:"custom" yaml:"custom"`
}

func Collect(dir string) (Snapshot, error) {
	s := Snapshot{Facts: Schema{1}, Custom: map[string]any{}}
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
