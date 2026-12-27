// Package schemata rewrites a package so that many mutants live in one build
// and are chosen at run time (mutant schemata).
//
// Instead of compiling one program per mutant, Build splices a run-time switch
// into the original source at each place a mutant applies. The package is then
// built once, and a mutant is activated by running the resulting test binary
// with GOMU_ACTIVE set to the mutant's ID; 0 or unset runs the original
// program.
//
// The source is edited by inserting text at the byte offsets of the mutated
// nodes, never by printing the AST again, so the lines of the original are
// kept. A mutant that cannot be expressed as a switch (a constant that the
// language requires, an operand whose type cannot be inferred, a labeled
// switch whose body is emptied, and so on) is left out of the plan; the caller
// runs it the old way.
package schemata

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"go/types"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
)

const (
	// EnvVar is the environment variable that selects the active mutant.
	EnvVar = "GOMU_ACTIVE"
	// EnvRecord is the environment variable that makes a run record which
	// sites it passes.
	EnvRecord = "GOMU_RECORD"
	// LoopExitCode is the exit status of a test binary that passed the site
	// of the active mutant more often than it was allowed to.
	LoopExitCode = 87
	// RecordStopExitCode is the exit status of a recording run that stopped
	// itself (see Plan.RecordStopValue).
	RecordStopExitCode = 89
	// LoopMessage is what such a test binary prints before it exits.
	LoopMessage = "gomu: the mutated site was passed more often than allowed"
)

// maxPasses bounds how many times the rewritten package is type-checked while
// sites that do not compile are being removed from it.
const maxPasses = 40

// Input is a mutant handed to Build.
type Input struct {
	// Index identifies the mutant to the caller.
	Index int
	// Path is the absolute path of the file the mutant is in.
	Path   string
	Mutant mutation.Mutant
}

// Plan is the result of rewriting a package.
type Plan struct {
	// Files maps the absolute path of each rewritten file to its new content.
	Files map[string][]byte
	// RuntimePath is where the file of the runtime package belongs, a path
	// that does not exist on disk, and Runtime is its content. The rewritten
	// files import it as RuntimeImport.
	RuntimePath   string
	Runtime       []byte
	RuntimeImport string
	// Nonce is part of the value of GOMU_ACTIVE; see ActiveValue.
	Nonce string
	// ID maps the Index of each mutant that is switched at run time to its
	// GOMU_ACTIVE value.
	ID map[int]int
	// Fallback maps the Index of each other mutant to the reason it is not.
	Fallback map[int]string
	// Key maps the Index of each mutant that is switched at run time to the
	// key its site is recorded under; see ParseRecord. Mutants of one site
	// that is passed as a whole share a key.
	Key map[int]int
	// Compared holds the GOMU_ACTIVE values of the mutants whose values a
	// recording run compares with the original's (see Record.Differ). A run
	// that passes and in which such a mutant never differs takes, with the
	// mutant on, the steps it takes without. The mutants not in it may differ
	// wherever their sites are passed.
	Compared map[int]bool
	// IDs is the number of mutant IDs, which are 1..IDs.
	IDs int
	// Funcs names the functions whose entry the plan records (see
	// WithFunctions): the function Funcs[i] is entered when the key FuncFirst+i
	// is passed. The name is that of analysis.FuncKey, shared by every function
	// of the name and the function literals in them. Funcs is empty unless
	// WithFunctions was given.
	Funcs     []string
	FuncFirst int
	// Untracked says why no function is recorded although WithFunctions was
	// given, and is empty otherwise.
	Untracked string
}

// switchable lists the mutant types Build can rewrite.
var switchable = map[string]bool{
	typeArithBinary: true, typeArithAssign: true, typeArithIncDec: true,
	typeBitBinary: true, typeBitAssign: true, typeCondBinary: true,
	typeLogicBinary: true, typeLogicNot: true, typeInvertNeg: true,
	typeSelfAssign: true, typeBranchCond: true, typeLoopCond: true,
	typeBreakCont: true, typeErrorNilify: true,
	typeEmptyBlock: true, typeStmtRemoval: true, typeExprRemoval: true,
	typeAssignRemoval: true, typeSwitchBody: true, typeStringLit: true,
	typeBoundary: true, typeReturnZero: true, typeReturnBool: true,
}

// ActiveValue returns the value of GOMU_ACTIVE that switches mutant id on, or
// with id 0 none. A run-time package built with another nonce ignores it.
func (p *Plan) ActiveValue(id int) string {
	return p.Nonce + ":" + strconv.Itoa(id)
}

// ActiveLimited is ActiveValue for a run that ends as soon as the site of mutant
// id has been passed limit times.
func (p *Plan) ActiveLimited(id int, limit int64) string {
	return p.ActiveValue(id) + ":" + strconv.FormatInt(limit, 10)
}

// ActiveReporting is ActiveLimited for a run that makes file when it first
// passes the site of mutant id; with file "" it makes none.
func (p *Plan) ActiveReporting(id int, limit int64, file string) string {
	return p.ActiveLimited(id, limit) + ":" + file
}

// RecordStopValue is RecordValue for a run that only asks whether the tests
// can be told apart from one run of all of them: it ends, with
// RecordStopExitCode, at the first site of a mutant passed from a test whose
// unit the stack does not give, since nothing it writes after that is used.
func (p *Plan) RecordStopValue(file string) string {
	below := p.FuncFirst
	if below == 0 {
		below = math.MaxInt32
	}

	return p.Nonce + "!" + strconv.Itoa(below) + ":" + file
}

// RecordValue returns the value of GOMU_RECORD that makes a run write the
// sites it passes to file.
func (p *Plan) RecordValue(file string) string {
	return p.Nonce + ":" + file
}

// nodeContext is what Build needs to know about a node's place in its file.
type nodeContext struct {
	node ast.Node
	// inStmtList reports that node is a statement of a block or of a case
	// clause, where an if statement may stand in its place.
	inStmtList bool
	// inPost reports that node is the post statement of a for statement, where
	// only a simple statement may stand.
	inPost bool
	// parents are the ancestors of node, the outermost first.
	parents []ast.Node
}

// parent returns the node that directly contains nc.node, or nil.
func (nc nodeContext) parent() ast.Node { return nc.ancestor(0) }

// ancestor returns the node n levels above the parent, or nil.
func (nc nodeContext) ancestor(n int) ast.Node {
	if i := len(nc.parents) - 1 - n; i >= 0 {
		return nc.parents[i]
	}

	return nil
}

// valuedFunc returns the body of the innermost function that contains the node
// if that function returns values, and nil if it does not or if the node is in
// no function.
func (nc nodeContext) valuedFunc() *ast.BlockStmt {
	for k := range nc.parents {
		var (
			ft   *ast.FuncType
			body *ast.BlockStmt
		)

		switch f := nc.ancestor(k).(type) {
		case *ast.FuncDecl:
			ft, body = f.Type, f.Body
		case *ast.FuncLit:
			ft, body = f.Type, f.Body
		default:
			continue
		}

		if ft.Results != nil && len(ft.Results.List) > 0 {
			return body
		}

		return nil
	}

	return nil
}

// fileInfo is a file of the package being rewritten.
type fileInfo struct {
	path  string
	index int
	ast   *ast.File
	tok   *token.File
	src   []byte
	sites []*site
	// constraint is the build constraint the file already has, if any.
	constraint span
	// unswitchable says why no site of the file can be switched; the entry into
	// its functions can still be recorded.
	unswitchable string
	// loops are the offsets of the loops of the file, once they are looked up.
	loops []int
	// out is the current rewritten content.
	out []byte
	// entries are the function bodies recorded in the file.
	entries []entry
}

type builder struct {
	// rtPkg is the runtime package as go/types sees it.
	rtPkg  *types.Package
	nonce  string
	pkg    *analysis.TypedPackage
	files  []*fileInfo
	byPath map[string]*fileInfo
	plan   *Plan
	// upgrade is set when the module's language version has no generics, which
	// the helpers need: each rewritten file then asks for go1.18 by itself.
	upgrade bool
	// blind is set when no values are compared.
	blind bool
	// faulting is set when reading what the program skips may end the process
	// (see faults).
	faulting bool
	// track is set while the entry into functions is recorded; testFiles are
	// the test files that are rewritten for it, and testOut those that were.
	track     bool
	testFiles []string
	testOut   map[string]bool
}

// Build rewrites the package pkg so that the mutants in inputs can be chosen at
// run time. All inputs must be mutants of files of pkg whose original program
// compiles.
//
// An error means the package as a whole cannot be rewritten, for example
// because it does not use generics-capable language version; the caller should
// run every mutant the old way.
func Build(pkg *analysis.TypedPackage, inputs []Input, opts ...Option) (*Plan, error) {
	if pkg == nil || !pkg.Clean {
		return nil, errors.New("schemata: the package did not type-check")
	}

	if pkg.Types == nil || len(pkg.Files) == 0 {
		return nil, errors.New("schemata: the package has no type information")
	}

	if pkg.ModulePath == "" || pkg.ModuleDir == "" {
		return nil, errors.New("schemata: the package is not in a module")
	}

	nonce, err := newNonce()
	if err != nil {
		return nil, err
	}

	b := &builder{
		nonce:    nonce,
		pkg:      pkg,
		upgrade:  needsGenerics(pkg.GoVersion),
		faulting: faults(pkg.Files),
		byPath:   make(map[string]*fileInfo),
		plan: &Plan{
			Files:         make(map[string][]byte),
			ID:            make(map[int]int),
			Key:           make(map[int]int),
			Compared:      make(map[int]bool),
			Fallback:      make(map[int]string),
			Nonce:         nonce,
			RuntimePath:   filepath.Join(pkg.ModuleDir, filepath.FromSlash(runtimeDir), runtimeName+".go"),
			RuntimeImport: pkg.ModulePath + "/" + runtimeDir,
		},
	}

	if _, err := os.Stat(filepath.Dir(b.plan.RuntimePath)); err == nil {
		return nil, fmt.Errorf("schemata: %s exists", filepath.Dir(b.plan.RuntimePath))
	}

	for _, opt := range opts {
		opt(b)
	}

	if err := b.checkRuntime(); err != nil {
		return nil, err
	}

	b.collect(inputs)

	if len(b.files) == 0 {
		return b.plan, nil
	}

	b.plan.IDs = b.assignIDs()
	b.linkObservations()

	if b.track {
		b.trackFunctions()
	}

	if err := b.settle(); err != nil {
		return nil, err
	}

	b.finish()

	return b.plan, nil
}

// collect finds the AST node of each mutant and groups the mutants by node
// into sites.
func (b *builder) collect(inputs []Input) {
	type nodeKey struct {
		start, end int
		kind       string
	}

	perFile := make(map[string][]Input)

	var order []string

	for _, in := range inputs {
		if _, seen := perFile[in.Path]; !seen {
			order = append(order, in.Path)
		}

		perFile[in.Path] = append(perFile[in.Path], in)
	}

	for _, path := range order {
		ins := perFile[path]

		fi, err := b.openFile(path)
		if err == nil && fi.unswitchable != "" {
			err = errors.New(fi.unswitchable)
		}

		if err != nil {
			for _, in := range ins {
				b.plan.Fallback[in.Index] = err.Error()
			}

			continue
		}

		wanted := make(map[nodeKey][]Input)

		for _, in := range ins {
			m := in.Mutant
			if !switchable[m.Type] {
				b.plan.Fallback[in.Index] = "the " + m.Type + " mutator is not switched at run time"

				continue
			}

			if m.NodeType == "" {
				b.plan.Fallback[in.Index] = "the mutant does not name its node"

				continue
			}

			k := nodeKey{m.StartOffset, m.EndOffset, m.NodeType}
			wanted[k] = append(wanted[k], in)
		}

		found := make(map[nodeKey]nodeContext)

		var stack []ast.Node

		ast.Inspect(fi.ast, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]

				return true
			}

			if start, end, ok := offsets(fi.tok, n); ok {
				k := nodeKey{start, end, kindOf(n)}
				if _, want := wanted[k]; want {
					found[k] = nodeContext{node: n, inStmtList: inStmtList(n, stack), inPost: inPost(n, stack), parents: slices.Clone(stack)}
				}
			}

			stack = append(stack, n)

			return true
		})

		// Keep the order the mutants came in.
		keys := make([]nodeKey, 0, len(wanted))
		for k := range wanted {
			keys = append(keys, k)
		}

		sort.Slice(keys, func(i, j int) bool { return wanted[keys[i]][0].Index < wanted[keys[j]][0].Index })

		// The mutants of the nodes of one constant expression share one site.
		var groups []*constGroup

		byRoot := make(map[ast.Node]*constGroup)
		points := make(map[ast.Expr]*site)

		for _, k := range keys {
			nc, ok := found[k]
			if !ok {
				b.fallbackAll(wanted[k], "the mutated node is not in the file")

				continue
			}

			for _, in := range wanted[k] {
				b.observe(fi, points, nc, in)
			}

			if root, ok := b.constRoot(nc); ok {
				g := byRoot[root.node]
				if g == nil {
					g = &constGroup{root: root}
					byRoot[root.node] = g
					groups = append(groups, g)
				}

				g.inputs = append(g.inputs, wanted[k]...)

				continue
			}

			b.addSite(fi, nc, wanted[k], b.newSite)
		}

		for _, g := range groups {
			b.addSite(fi, g.root, g.inputs, b.newConstSite)
		}
	}
}

// constGroup is the mutants in a constant expression, with the largest
// constant expression that holds them.
type constGroup struct {
	root   nodeContext
	inputs []Input
}

// addSite adds to fi the site that build makes of the inputs at nc, or records
// why they are not switched.
func (b *builder) addSite(fi *fileInfo, nc nodeContext, inputs []Input, build func(*fileInfo, nodeContext, []Input) (*site, string)) {
	s, reason := build(fi, nc, inputs)
	if s == nil {
		b.fallbackAll(inputs, reason)

		return
	}

	fi.sites = append(fi.sites, s)

	for _, rej := range s.rejected {
		b.plan.Fallback[rej.in.Index] = rej.reason
	}
}

// fallbackAll records reason for every input.
func (b *builder) fallbackAll(inputs []Input, reason string) {
	for _, in := range inputs {
		b.plan.Fallback[in.Index] = reason
	}
}

// openFile loads the file at path, which must belong to the package.
func (b *builder) openFile(path string) (*fileInfo, error) {
	if fi, ok := b.byPath[path]; ok {
		return fi, nil
	}

	i, ok := b.pkg.Index(path)
	if !ok {
		return nil, errors.New("the file is not part of the type-checked package")
	}

	src, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the file: %w", err)
	}

	f := b.pkg.Files[i]

	tok := b.pkg.Fset.File(f.FileStart)
	if tok == nil || tok.Size() != len(src) {
		return nil, errors.New("the file changed since it was type-checked")
	}

	fi := &fileInfo{path: path, index: i, ast: f, tok: tok, src: src}

	if b.upgrade {
		// A file with no site needs no build line, so it is rewritten to record
		// its functions whatever its constraint looks like.
		fi.constraint, err = findConstraint(src, tok.Offset(f.Package))
		if err != nil {
			fi.unswitchable = err.Error()
		}
	}

	b.files = append(b.files, fi)
	b.byPath[path] = fi

	return fi, nil
}

// assignIDs gives every site a block of consecutive IDs, starting at 1, in file
// and source order. It returns how many it gave out.
func (b *builder) assignIDs() int {
	slices.SortFunc(b.files, func(x, y *fileInfo) int { return x.index - y.index })

	next := 1

	for _, fi := range b.files {
		slices.SortFunc(fi.sites, func(x, y *site) int {
			// A point goes around the site of the same code.
			return cmp.Or(x.start-y.start, y.end-x.end, x.rank()-y.rank())
		})

		for _, s := range fi.sites {
			for _, v := range s.members() {
				v.id = next
				next++
			}
		}
	}

	return next - 1
}

// settle renders the files and type-checks the result, removing the sites that
// do not compile, until it does.
func (b *builder) settle() error {
	for range maxPasses {
		for _, fi := range b.files {
			b.render(fi)
		}

		bad, err := b.check()
		if err != nil {
			return err
		}

		if len(bad) == 0 {
			return nil
		}

		if dropObservations(bad) {
			continue
		}

		for s, msg := range bad {
			s.demoted = "does not compile as a switch: " + msg
		}
	}

	return errors.New("schemata: the rewritten package still does not type-check")
}

// finish moves the outcome into the plan.
func (b *builder) finish() {
	opTable := make(map[int]token.Token)
	values := valueTables{watch: map[int][]int{}, kinds: map[int]int{}}

	for _, fi := range b.files {
		live := 0

		for _, s := range fi.sites {
			if s.demoted != "" {
				for _, v := range s.members() {
					b.plan.Fallback[v.in.Index] = s.demoted
				}

				continue
			}

			if s.form == formObserve {
				for _, o := range s.compared() {
					b.plan.Compared[o.id] = true
				}

				continue
			}

			live++

			for _, w := range s.watch {
				b.plan.Compared[w.id] = true
				// A helper looks up the site it serves, and the one of a
				// returned error serves one mutant of the site.
				at := s.lo()
				if s.form == formReturn {
					at = w.id
				}

				values.watch[at] = append(values.watch[at], w.id)
				values.kinds[w.id] = w.kind
			}

			for _, v := range s.members() {
				b.plan.ID[v.in.Index] = v.id
				b.plan.Key[v.in.Index] = s.key(v)

				if v.tok != token.ILLEGAL && s.usesTable() {
					opTable[v.id] = v.tok
				}
			}
		}

		if live > 0 || len(fi.entries) > 0 {
			b.plan.Files[fi.path] = fi.out
		}
	}

	b.plan.Runtime = runtimeSource(opTable, values, b.nonce, b.plan.IDs+len(b.plan.Funcs), false)
}

// rank orders the sites of the same bytes.
func (s *site) rank() int {
	if s.form == formObserve {
		return 0
	}

	return 1
}

// usesTable reports whether the site reads its operator from the operator
// table.
func (s *site) usesTable() bool {
	switch s.form {
	case formArith, formBit, formShift, formCmp:
		return true
	}

	return false
}

// checkRuntime type-checks the runtime package once, so that the rewritten
// files can import it.
func (b *builder) checkRuntime() error {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, b.plan.RuntimePath, runtimeSource(nil, valueTables{}, b.nonce, 0, true), parser.SkipObjectResolution)
	if err != nil {
		return fmt.Errorf("schemata: the runtime package does not parse: %w", err)
	}

	conf := types.Config{Sizes: b.pkg.Sizes, GoVersion: b.langVersion()}

	b.rtPkg, err = conf.Check(b.plan.RuntimeImport, fset, []*ast.File{f}, nil)
	if err != nil {
		return fmt.Errorf("schemata: the runtime package does not type-check: %w", err)
	}

	return nil
}

// newNonce returns a random string that identifies one build.
func newNonce() (string, error) {
	var raw [8]byte

	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("schemata: cannot make a nonce: %w", err)
	}

	return hex.EncodeToString(raw[:]), nil
}

// check type-checks the rewritten package. It returns the sites whose text the
// type checker rejects, with the reasons.
func (b *builder) check() (map[*site]string, error) {
	fset := b.pkg.Fset

	var added []*token.File

	defer func() {
		for _, f := range added {
			fset.RemoveFile(f)
		}
	}()

	parse := func(path string, src []byte) (*ast.File, error) {
		f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
		if f != nil {
			added = append(added, fset.File(f.FileStart))
		}

		if err != nil {
			return f, fmt.Errorf("parse %s: %w", path, err)
		}

		return f, nil
	}

	files := slices.Clone(b.pkg.Files)
	parsed := make(map[*fileInfo]*ast.File)
	bad := make(map[*site]string)

	for _, fi := range b.files {
		f, err := parse(fi.path, fi.out)
		if err != nil {
			var list scanner.ErrorList
			if !errors.As(err, &list) {
				return nil, fmt.Errorf("schemata: the rewritten file does not parse: %w", err)
			}

			for _, e := range list {
				s := fi.siteAt(e.Pos.Offset)
				if s == nil {
					return nil, fmt.Errorf("schemata: syntax error outside any site: %w", err)
				}

				bad[s] = e.Msg
			}

			continue
		}

		files[fi.index] = f
		parsed[fi] = f
	}

	if len(bad) > 0 {
		return bad, nil
	}

	// The runtime package was checked once, in checkRuntime; the operator table
	// it is given later cannot make a site fail to type-check.
	var typeErrs []types.Error

	conf := types.Config{
		Importer: importerFunc(func(path string) (*types.Package, error) {
			if path == b.plan.RuntimeImport {
				return b.rtPkg, nil
			}

			return b.pkg.Import(path)
		}),
		Sizes:     b.pkg.Sizes,
		GoVersion: b.langVersion(),
		Error: func(err error) {
			if te, ok := errors.AsType[types.Error](err); ok {
				typeErrs = append(typeErrs, te)
			}
		},
	}

	_, _ = conf.Check(b.pkg.Path, fset, files, nil)

	for _, te := range typeErrs {
		pos := fset.PositionFor(te.Pos, false)

		fi := b.byPath[pos.Filename]
		if fi == nil {
			return nil, fmt.Errorf("schemata: %s: %s", pos, te.Msg)
		}

		if s := fi.siteAt(pos.Offset); s != nil {
			if _, seen := bad[s]; !seen {
				bad[s] = te.Msg
			}

			continue
		}

		// An error that is not in a site's text, such as "missing return" at
		// the end of a function, is the effect of some site of that
		// declaration: give up on all of them.
		culprits := fi.sitesOfDecl(parsed[fi], fi.tokenFile(fset, parsed[fi]), pos.Offset)
		if len(culprits) == 0 {
			return nil, fmt.Errorf("schemata: %s: %s", pos, te.Msg)
		}

		for _, s := range culprits {
			if _, seen := bad[s]; !seen {
				bad[s] = te.Msg
			}
		}
	}

	return bad, nil
}

// tokenFile returns the position file of the parsed rewritten file f.
func (fi *fileInfo) tokenFile(fset *token.FileSet, f *ast.File) *token.File {
	if f == nil {
		return nil
	}

	return fset.File(f.FileStart)
}

// sitesOfDecl returns the live sites written inside the top-level declaration
// of the rewritten file f that contains the byte offset off.
func (fi *fileInfo) sitesOfDecl(f *ast.File, tok *token.File, off int) []*site {
	if f == nil || tok == nil {
		return nil
	}

	for _, decl := range f.Decls {
		start, end, ok := offsets(tok, decl)
		if !ok || off < start || off >= end {
			continue
		}

		var found []*site

		for _, s := range fi.sites {
			if s.demoted == "" && len(s.spans) > 0 && s.spans[0].start >= start && s.spans[0].end <= end {
				found = append(found, s)
			}
		}

		return found
	}

	return nil
}

// siteAt returns the innermost live site whose rewritten text contains the byte
// offset off of the rewritten file.
func (fi *fileInfo) siteAt(off int) *site {
	var (
		best     *site
		bestSize int
	)

	for _, s := range fi.sites {
		if s.demoted != "" {
			continue
		}

		for _, sp := range s.spans {
			if off < sp.start || off >= sp.end {
				continue
			}

			if size := sp.end - sp.start; best == nil || size < bestSize {
				best, bestSize = s, size
			}
		}
	}

	return best
}

// importerFunc adapts a function to types.Importer.
type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

// kindOf returns the AST type name of n without the package qualifier.
func kindOf(n ast.Node) string {
	return fmt.Sprintf("%T", n)[len("*ast."):]
}

// offsets returns the byte offsets [start, end) of n in f.
func offsets(f *token.File, n ast.Node) (start, end int, ok bool) {
	pos, endPos := n.Pos(), n.End()
	if !pos.IsValid() || endPos < pos || int(pos) < f.Base() || int(endPos) > f.Base()+f.Size() {
		return 0, 0, false
	}

	return f.Offset(pos), f.Offset(endPos), true
}

// inPost reports whether n, with ancestors, is the post statement of a for
// statement.
func inPost(n ast.Node, ancestors []ast.Node) bool {
	if len(ancestors) == 0 {
		return false
	}

	loop, ok := ancestors[len(ancestors)-1].(*ast.ForStmt)

	return ok && loop.Post == n
}

// inStmtList reports whether n, with ancestors, is a statement of a statement
// list.
func inStmtList(n ast.Node, ancestors []ast.Node) bool {
	if len(ancestors) == 0 {
		return false
	}

	parent := ancestors[len(ancestors)-1]

	if labeled, ok := parent.(*ast.LabeledStmt); ok && labeled.Stmt == n {
		if len(ancestors) < 2 {
			return false
		}

		n, parent = parent, ancestors[len(ancestors)-2]
	}

	switch p := parent.(type) {
	case *ast.BlockStmt, *ast.CaseClause:
		return true
	case *ast.CommClause:
		return p.Comm != n
	}

	return false
}
