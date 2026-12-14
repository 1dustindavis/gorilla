// Package condition owns the expression environment and resource limits.
package condition

import (
	"errors"
	"fmt"
	"strings"

	"github.com/1dustindavis/gorilla/pkg/facts"
	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/file"
	"github.com/expr-lang/expr/vm"
)

type Program struct{ code *vm.Program }

// Restrict the engine to bounded operations over input data. In particular
// ranges, comprehensions and calls would escape the input collection bounds.
type profile struct{ err error }

func (p *profile) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.IdentifierNode, *ast.MemberNode, *ast.BoolNode, *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.NilNode, *ast.ArrayNode, *ast.UnaryNode, *ast.ConditionalNode:
		return
	case *ast.BinaryNode:
		switch n.Operator {
		case "==", "!=", "<", ">", "<=", ">=", "&&", "||", "and", "or", "in", "contains", "startsWith", "endsWith", "-", "*", "/", "%":
			return
		}
	}
	p.err = errors.New("unsupported operation in manifest condition")
}

func Compile(source string) (Program, error) {
	if len(source) > 4096 || strings.TrimSpace(source) == "" {
		return Program{}, errors.New("condition must contain 1 to 4096 bytes")
	}
	allowed := new(profile)
	code, err := expr.Compile(source, expr.Env(facts.Snapshot{}), expr.AsBool(), expr.WarnOnAny(), expr.MaxNodes(1000), expr.DisableAllBuiltins(), expr.Optimize(false), expr.Patch(allowed))
	if err != nil {
		return Program{}, err
	}
	if allowed.err != nil {
		return Program{}, allowed.err
	}
	return Program{code}, nil
}

func (p Program) Match(s facts.Snapshot) (bool, error) {
	result, err := (&vm.VM{MemoryBudget: 65536}).Run(p.code, s)
	if err != nil {
		// Runtime errors can include substituted custom data.
		var loc *file.Error
		if errors.As(err, &loc) {
			return false, fmt.Errorf("evaluation failed at %d:%d (check fact types and missing keys)", loc.Line, loc.Column+1)
		}
		return false, errors.New("condition evaluation failed")
	}
	b, ok := result.(bool)
	if !ok {
		return false, errors.New("expected boolean condition")
	}
	return b, nil
}
