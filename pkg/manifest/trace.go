package manifest

// Trace records one traversal. Keep logical repository names, never download
// URLs, expression text, fact values, or errors containing those values.
type Trace struct {
	Manifests      []string
	LocalManifests []string          `json:",omitempty"`
	FailedManifest string            `json:",omitempty"`
	Conditions     []ConditionResult `json:",omitempty"`
}

type ConditionResult struct {
	Manifest string
	Block    int
	Line     int
	Outcome  string
}

func (t *Trace) condition(source string, block, line int, outcome string) {
	if t != nil {
		t.Conditions = append(t.Conditions, ConditionResult{source, block, line, outcome})
	}
}
