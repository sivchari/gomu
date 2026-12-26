package schemata

import (
	"go/ast"
	"go/token"
	"go/types"
	"slices"
)

// Observations. A run can only tell a mutant from the original where the
// mutated expression gives it another value, so a recording run also writes
// down, for the mutants whose values it can compare, that it did (see
// Record.Differ).
//
// A mutant is compared in one of two places. A point is the largest expression
// around it that yields a bool and does nothing but that, or panic: it is
// evaluated once more as it is and once as each of its mutants has it. Where
// there is none, the helper or wrapper at the mutated operator compares the
// values the program computes anyway. A mutant in neither is not compared, and
// counts as different wherever its site is passed.

// maxPoint bounds the bytes of a point, which is written once more for each of
// its mutants: in a long chain that grows with its square.
const maxPoint = 512

// Kinds of the mutants of && and || that the first operand is watched for, as
// the runtime package numbers them.
const (
	kindValue   = iota // compared in the helper of the operator
	kindLeft           // the first operand alone
	kindCompare        // == for &&, != for ||
	kindSwap           // || for &&, && for ||
)

// observed is one mutant of a point.
type observed struct {
	// index is the Input.Index of the mutant.
	index int
	// text is the expression of the point as the mutant has it.
	text string
	// site and id are what the mutant was switched at.
	site *site
	id   int
}

// watched is a mutant whose value is compared at its operator.
type watched struct {
	id   int
	kind int
}

// WithoutValues makes Build compare no values while recording, and write no
// function literal for it. A recording that shuffles the tests says nothing
// about the values another order gives, and under the race detector the
// operands a comparison evaluates once more would report races the program does
// not have.
func WithoutValues() Option {
	return func(b *builder) { b.blind = true }
}

// faults reports whether the package of files can make pointers that are
// neither nil nor good, which end the process where they are read: no recover
// stops that. A pointer that another package or a test makes so is not seen.
func faults(files []*ast.File) bool {
	return slices.ContainsFunc(files, func(f *ast.File) bool {
		return slices.ContainsFunc(f.Imports, func(s *ast.ImportSpec) bool {
			return s.Path.Value == `"unsafe"` || s.Path.Value == `"C"`
		})
	})
}

// observe plans a point for the mutant in, whose node is at nc, if its change
// stays within one. points holds the sites of the points of the file so far.
func (b *builder) observe(fi *fileInfo, points map[ast.Expr]*site, nc nodeContext, in Input) {
	if b.blind {
		return
	}

	target, with, ok := replacement(fi, nc.node, in.Mutant.Type, in.Mutant.Original, in.Mutant.Mutated)
	if !ok {
		return
	}

	// The outermost expression decides the most: inside it a value may differ
	// and the whole may not. What is pure holds only what is pure.
	var point ast.Expr

	for i, e := 0, target; e != nil && b.pure(e); i++ {
		if b.boolean(e) && int(e.End()-e.Pos()) <= maxPoint {
			point = e
		}

		// Where target is a condition, nc is its statement, and the ancestors
		// of a statement start with another: the walk ends at the condition.
		e, _ = nc.ancestor(i).(ast.Expr)
	}

	if point == nil {
		return
	}

	start, end, _ := offsets(fi.tok, point)
	from, to, _ := offsets(fi.tok, target)

	s := points[point]
	if s == nil {
		s = &site{file: fi, node: point, start: start, end: end, form: formObserve}
		points[point] = s
		fi.sites = append(fi.sites, s)
	}

	text := string(fi.src[start:from]) + "(" + with + ")" + string(fi.src[to:end])
	s.obs = append(s.obs, observed{index: in.Index, text: oneLine([]byte(text))})
}

// replacement returns the expression a mutant of node changes, and the source
// that stands there with the mutant on.
func replacement(fi *fileInfo, node ast.Node, typ, original, mutated string) (ast.Expr, string, bool) {
	src := func(e ast.Expr) string {
		start, end, _ := offsets(fi.tok, e)

		return "(" + string(fi.src[start:end]) + ")"
	}

	switch n := node.(type) {
	case *ast.IfStmt:
		return n.Cond, mutated, typ == typeBranchCond
	case *ast.ForStmt:
		return n.Cond, mutated, typ == typeLoopCond
	case *ast.BasicLit:
		return n, mutated, typ == typeBoundary || typ == typeStringLit
	case *ast.UnaryExpr:
		return n, src(n.X), typ == typeLogicNot && n.Op == token.NOT || typ == typeInvertNeg && n.Op == token.SUB
	case *ast.BinaryExpr:
		if original != n.Op.String() {
			break
		}

		switch typ {
		case typeCondBinary, typeLogicBinary, typeArithBinary, typeBitBinary:
		default:
			return nil, "", false
		}

		switch mutated {
		case litTrue, litFalse:
			return n, mutated, true
		case litLeft:
			return n, src(n.X), true
		case litRight:
			return n, src(n.Y), true
		}

		return n, src(n.X) + " " + mutated + " " + src(n.Y), true
	}

	return nil, "", false
}

// boolean reports whether e is a bool that is not constant.
func (b *builder) boolean(e ast.Expr) bool {
	tv := b.pkg.Info.Types[e]
	if tv.Value != nil {
		return false
	}

	// A named boolean type would not mix with the bool of the observation.
	return isPlainBool(types.Unalias(tv.Type))
}

// pure reports whether evaluating e does nothing but yield a value or panic: it
// runs no code of the program and touches no channel. It reads no map either:
// a comparison evaluates operands the program may skip, and reading a map
// another goroutine is writing ends the process. So does reading a bad pointer,
// so nothing is pure where the package can make one.
func (b *builder) pure(e ast.Expr) bool {
	pure := !b.faulting

	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.CompositeLit:
			pure = false
		case *ast.SelectorExpr:
			// A method value of a nil interface panics where it is not called.
			sel := b.pkg.Info.Selections[n]
			pure = pure && (sel == nil || sel.Kind() == types.FieldVal)
		case *ast.UnaryExpr:
			pure = pure && n.Op != token.AND && n.Op != token.ARROW
		case *ast.IndexExpr:
			pure = pure && !b.mayBeMap(n.X)
		case *ast.CallExpr:
			pure = pure && b.quiet(n)
		}

		return pure
	})

	return pure
}

// mayBeMap reports whether indexing e may read a map. A type parameter may
// stand for one.
func (b *builder) mayBeMap(e ast.Expr) bool {
	t := b.typeOf(e)
	if t == nil {
		return true
	}

	if _, param := types.Unalias(t).(*types.TypeParam); param {
		return true
	}

	_, isMap := t.Underlying().(*types.Map)

	return isMap
}

// quiet reports whether the call itself runs no code of the program: it is a
// conversion, or a builtin that only reads its arguments.
func (b *builder) quiet(call *ast.CallExpr) bool {
	if b.pkg.Info.Types[call.Fun].IsType() {
		return true
	}

	// What is no identifier leaves id nil, which names nothing.
	id, _ := ast.Unparen(call.Fun).(*ast.Ident)
	builtin, ok := b.pkg.Info.Uses[id].(*types.Builtin)

	return ok && slices.Contains([]string{"len", "cap", "min", "max"}, builtin.Name())
}

// linkObservations tells each mutant of a point where it is switched, which is
// known once the IDs are given out, and picks the mutants of no point whose
// values their operator can compare.
func (b *builder) linkObservations() {
	if b.blind {
		return
	}

	type at struct {
		s  *site
		id int
	}

	switched := make(map[int]at)
	pointed := make(map[int]bool)

	for _, fi := range b.files {
		for _, s := range fi.sites {
			for _, v := range s.members() {
				switched[v.in.Index] = at{s, v.id}
			}

			for _, o := range s.obs {
				pointed[o.index] = true
			}
		}
	}

	for _, fi := range b.files {
		for _, s := range fi.sites {
			for i := range s.obs {
				a := switched[s.obs[i].index]
				s.obs[i].site, s.obs[i].id = a.s, a.id
			}

			for i := range s.vars {
				v := &s.vars[i]
				if kind, ok := b.comparable(s, v); ok && !pointed[v.in.Index] {
					s.watch = append(s.watch, watched{id: v.id, kind: kind})
				}
			}
		}
	}
}

// comparable reports whether the value v gives can be told from the original's
// with what the site s computes anyway, and how.
func (b *builder) comparable(s *site, v *variant) (int, bool) {
	switch s.form {
	case formArith, formBit, formShift:
		return kindValue, true
	case formCmp:
		// != gives another value than == every time, so there is nothing to
		// learn. That is all CmpE, whose helper compares nothing, can be asked.
		negation := s.orig == token.EQL && v.tok == token.NEQ || s.orig == token.NEQ && v.tok == token.EQL

		return kindValue, v.tok != token.ILLEGAL && !negation
	case formNeg:
		return kindValue, true
	case formReturn:
		return kindValue, v.in.Mutant.Type == typeErrorNilify
	case formLogic:
		// The second operand alone, and a constant, skip the first, which may
		// have done something.
		switch {
		case v.in.Mutant.Mutated == litLeft:
			return kindLeft, true
		case v.tok != token.ILLEGAL:
			return kindCompare, true
		}
	case formAnd, formOr:
		n, _ := s.node.(*ast.BinaryExpr)

		return kindSwap, b.pure(n.Y)
	}

	return 0, false
}

// compared returns the mutants of the point s that are still switched.
func (s *site) compared() []observed {
	var out []observed

	for _, o := range s.obs {
		if o.site != nil && o.site.demoted == "" {
			out = append(out, o)
		}
	}

	return out
}

// writeObserve writes the expression of the point behind its observation, which
// only a recording run makes and which leaves the expression to be evaluated as
// it stands.
func (s *site) writeObserve(r *renderer) {
	r.lit("(%[1]s.Rec() && %[1]s.Observe(func() bool { return %[2]s }", rtAlias, oneLine(r.fi.src[s.start:s.end]))

	for _, o := range s.compared() {
		r.lit(", %s.Alt{ID: %d, Value: func() bool { return %s }}", rtAlias, o.id, o.text)
	}

	r.lit(") || (")
	r.text(s.start, s.end, s.kids)
	r.lit("))")
}

// writeFirst writes the first operand of the && or || of s, behind the wrapper
// that compares its mutants where any is compared.
func (s *site) writeFirst(r *renderer, y ast.Expr, write func()) {
	if len(s.watch) == 0 {
		write()

		return
	}

	n, _ := s.node.(*ast.BinaryExpr)

	r.lit("%s.Logic(%d, %t, ", rtAlias, s.lo(), n.Op == token.LAND)
	write()

	if !r.b.pure(y) {
		r.lit(", nil)")

		return
	}

	start, end, _ := offsets(r.fi.tok, y)
	r.lit(", func() bool { return %s })", oneLine(r.fi.src[start:end]))
}

// dropObservations gives up the observations among bad, and reports whether
// there were any. It is done before any mutant is given up, since what does not
// compile there may be all that is wrong.
func dropObservations(bad map[*site]string) bool {
	dropped := false

	for s, msg := range bad {
		switch {
		case s.form == formObserve:
			s.demoted = msg
			dropped = true
		case len(s.watch) > 0:
			s.watch = nil
			dropped = true
		}
	}

	return dropped
}
