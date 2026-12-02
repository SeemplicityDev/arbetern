package pgguard

import (
	"strings"

	pg "github.com/pganalyze/pg_query_go/v6"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// walk calls visit for n and every node below it, skipping the nodes under one for which visit returns false.
func walk(n *pg.Node, visit func(*pg.Node) bool) {
	if n == nil || n.Node == nil || !visit(n) {
		return
	}
	descend(n.ProtoReflect(), visit)
}

func descend(m protoreflect.Message, visit func(*pg.Node) bool) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if fd.Kind() != protoreflect.MessageKind {
			return true
		}
		if fd.IsList() {
			list := v.List()
			for i := range list.Len() {
				child(list.Get(i).Message(), visit)
			}
			return true
		}
		child(v.Message(), visit)
		return true
	})
}

func child(m protoreflect.Message, visit func(*pg.Node) bool) {
	if n, ok := m.Interface().(*pg.Node); ok {
		walk(n, visit)
		return
	}
	descend(m, visit)
}

// first returns the first error check reports for a node of n's tree.
func first(n *pg.Node, check func(*pg.Node) error) error {
	var err error
	walk(n, func(c *pg.Node) bool {
		if err == nil {
			err = check(c)
		}
		return err == nil
	})
	return err
}

// key identifies an expression by its shape, so the same expression written twice compares equal.
func key(n *pg.Node) string {
	c := proto.Clone(n)
	clearLocations(c.ProtoReflect())
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	return string(b)
}

func clearLocations(m protoreflect.Message) {
	var located []protoreflect.FieldDescriptor
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.Name() == "location":
			located = append(located, fd)
		case fd.Kind() != protoreflect.MessageKind:
		case fd.IsList():
			list := v.List()
			for i := range list.Len() {
				clearLocations(list.Get(i).Message())
			}
		default:
			clearLocations(v.Message())
		}
		return true
	})
	for _, fd := range located {
		m.Clear(fd)
	}
}

func funcName(fc *pg.FuncCall) string {
	if len(fc.Funcname) == 0 {
		return ""
	}
	return strings.ToLower(fc.Funcname[len(fc.Funcname)-1].GetString_().GetSval())
}

// columnNames returns a column reference's name parts, lower case, and whether it ends in *.
func columnNames(cr *pg.ColumnRef) (names []string, star bool) {
	for _, f := range cr.Fields {
		if f.GetAStar() != nil {
			star = true
			continue
		}
		names = append(names, strings.ToLower(f.GetString_().GetSval()))
	}
	return names, star
}

func columnText(cr *pg.ColumnRef) string {
	names, star := columnNames(cr)
	if star {
		names = append(names, "*")
	}
	return strings.Join(names, ".")
}

// conjuncts splits a boolean expression at its top-level ANDs.
func conjuncts(n *pg.Node) []*pg.Node {
	if n == nil {
		return nil
	}
	if b := n.GetBoolExpr(); b != nil && b.Boolop == pg.BoolExprType_AND_EXPR {
		var out []*pg.Node
		for _, a := range b.Args {
			out = append(out, conjuncts(a)...)
		}
		return out
	}
	return []*pg.Node{n}
}

func isOperator(e *pg.A_Expr, kind pg.A_Expr_Kind, op string) bool {
	return e.Kind == kind && len(e.Name) == 1 && e.Name[0].GetString_().GetSval() == op
}

func literal(n *pg.Node) bool {
	if tc := n.GetTypeCast(); tc != nil {
		n = tc.Arg
	}
	c := n.GetAConst()
	return c != nil && !c.Isnull
}

func hasColumn(n *pg.Node) bool {
	return first(n, func(c *pg.Node) error {
		if c.GetColumnRef() != nil {
			return errFound
		}
		return nil
	}) != nil
}

// equalsColumn reports a = b where one side is a column and the other an expression of columns.
func equalsColumn(n *pg.Node) bool {
	e := n.GetAExpr()
	if e == nil || !isOperator(e, pg.A_Expr_Kind_AEXPR_OP, "=") {
		return false
	}
	return (e.Lexpr.GetColumnRef() != nil && hasColumn(e.Rexpr)) || (e.Rexpr.GetColumnRef() != nil && hasColumn(e.Lexpr))
}
