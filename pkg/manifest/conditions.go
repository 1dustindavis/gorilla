package manifest

import (
	"fmt"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/condition"
	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/1dustindavis/gorilla/pkg/gorillalog"
	"go.yaml.in/yaml/v4"
)

type resolver struct {
	trace    *Trace
	collect  func() (facts.Snapshot, error)
	snapshot *facts.Snapshot
}

// AllBranches checks conditions without collecting facts. Cleanup must keep
// roots from every possible endpoint, including currently inactive branches.
func AllBranches(source string, data []byte) (Item, error) {
	return (*resolver)(nil).parse(source, data, false)
}

func (r *resolver) parse(source string, data []byte, local bool) (Item, error) {
	var doc struct {
		Item   `yaml:",inline"`
		Blocks yaml.Node `yaml:"conditional_items"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Item{}, fmt.Errorf("%s: %w", source, err)
	}
	if doc.Blocks.Kind != 0 && doc.Blocks.Kind != yaml.SequenceNode {
		return Item{}, fmt.Errorf("%s: conditional_items must be a list", source)
	}
	var trace *Trace
	if r != nil {
		trace = r.trace
	}
	for i, n := range doc.Blocks.Content {
		origin := fmt.Sprintf("%s conditional_items[%d] line %d", source, i+1, n.Line)
		sourceText, fragment, err := block(n, local)
		if err != nil {
			trace.condition(source, i+1, n.Line, "invalid_block")
			return Item{}, fmt.Errorf("%s: %w", origin, err)
		}
		program, err := condition.Compile(sourceText)
		if err != nil {
			trace.condition(source, i+1, n.Line, "compile_failed")
			return Item{}, fmt.Errorf("%s: %w", origin, err)
		}
		if r != nil {
			if r.snapshot == nil {
				s, err := r.collect()
				if err != nil {
					trace.condition(source, i+1, n.Line, "facts_failed")
					return Item{}, fmt.Errorf("%s: %w", origin, err)
				}
				r.snapshot = &s
			}
			match, err := program.Match(*r.snapshot)
			if err != nil {
				trace.condition(source, i+1, n.Line, "evaluation_failed")
				return Item{}, fmt.Errorf("%s: %w", origin, err)
			}
			gorillalog.Debug(origin, " expression=", sourceText, " matched=", match)
			if !match {
				trace.condition(source, i+1, n.Line, "unmatched")
				continue
			}
			trace.condition(source, i+1, n.Line, "matched")
		}
		doc.Installs = append(doc.Installs, fragment.Installs...)
		doc.Updates = append(doc.Updates, fragment.Updates...)
		doc.Uninstalls = append(doc.Uninstalls, fragment.Uninstalls...)
		doc.OptionalInstalls = append(doc.OptionalInstalls, fragment.OptionalInstalls...)
		doc.Includes = append(doc.Includes, fragment.Includes...)
	}
	return doc.Item, nil
}

func block(n *yaml.Node, local bool) (string, Item, error) {
	var item Item
	var source string
	if n.Kind != yaml.MappingNode {
		return "", item, fmt.Errorf("expected mapping")
	}
	lists := map[string]*[]string{"managed_installs": &item.Installs, "managed_updates": &item.Updates, "managed_uninstalls": &item.Uninstalls, "optional_installs": &item.OptionalInstalls}
	if !local {
		lists["included_manifests"] = &item.Includes
	}
	seen := map[string]bool{}
	for i := 0; i < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.ShortTag() != "!!str" || seen[k.Value] {
			return "", item, fmt.Errorf("invalid or duplicate key at line %d", k.Line)
		}
		seen[k.Value] = true
		if k.Value == "condition" {
			if v.Kind != yaml.ScalarNode || v.ShortTag() != "!!str" {
				return "", item, fmt.Errorf("condition must be a string")
			}
			source = v.Value
			continue
		}
		dst := lists[k.Value]
		if dst == nil {
			return "", item, fmt.Errorf("unsupported field %q", k.Value)
		}
		if v.Kind != yaml.SequenceNode {
			return "", item, fmt.Errorf("%s must be a list", k.Value)
		}
		for _, entry := range v.Content {
			if entry.Kind != yaml.ScalarNode || entry.ShortTag() != "!!str" || strings.TrimSpace(entry.Value) == "" {
				return "", item, fmt.Errorf("invalid %s entry at line %d", k.Value, entry.Line)
			}
			*dst = append(*dst, entry.Value)
		}
	}
	return source, item, nil
}
