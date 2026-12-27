package analysis

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// xtestPrefix starts the key of a function of an external test package
// ("package x_test"), whose names are not those of the package under test.
const xtestPrefix = "xtest:"

// unkeyedDirectives are the directives of functions that must not be given code
// of their own to run: a nosplit function may not call anything, for one.
var unkeyedDirectives = []string{
	"//go:nosplit", "//go:nowritebarrier", "//go:nowritebarrierrec",
	"//go:yeswritebarrierrec", "//go:systemstack",
}

// FuncName returns the name of a function the way a mutant names the function
// that holds it: "Name" for a function and "Recv.Name" for a method, without
// the pointer or the type parameters of the receiver.
func FuncName(decl *ast.FuncDecl) string {
	if decl.Recv != nil && len(decl.Recv.List) == 1 {
		if recv := receiverTypeName(decl.Recv.List[0].Type); recv != "" {
			return recv + "." + decl.Name.Name
		}
	}

	return decl.Name.Name
}

// receiverTypeName returns the type name of a method receiver, without
// pointers, parentheses or type arguments.
func receiverTypeName(expr ast.Expr) string {
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.ParenExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// FuncKey returns the key under which the function decl of file f is recorded
// and hashed: FuncName, with a prefix for an external test package. The second
// result is false for a function that has no key of its own and is part of what
// the whole package depends on instead: init functions, which run on their own,
// the blank function, one without a body, and one whose directives forbid the
// calls that recording a pass takes.
func FuncKey(f *ast.File, decl *ast.FuncDecl) (string, bool) {
	if decl.Body == nil || decl.Name.Name == "init" || decl.Name.Name == "_" {
		return "", false
	}

	if decl.Doc != nil {
		for _, c := range decl.Doc.List {
			for _, d := range unkeyedDirectives {
				if c.Text == d || strings.HasPrefix(c.Text, d+" ") {
					return "", false
				}
			}
		}
	}

	key := FuncName(decl)
	if strings.HasSuffix(f.Name.Name, "_test") {
		key = xtestPrefix + key
	}

	return key, true
}

// fileSummary is what hashing finds in one Go file of a package.
type fileSummary struct {
	// global is the hash of everything in the file that no keyed function owns,
	// or "" when there is nothing: a file of functions only, which a package may
	// gain or lose without any other part of it changing.
	global string
	// funcs maps a function key to the hashes of the declarations that have it.
	funcs map[string][]string
}

var (
	posType     = reflect.TypeFor[token.Pos]()
	commentType = reflect.TypeFor[*ast.CommentGroup]()
)

// writeAST writes what v, a node of the syntax tree, says: its kinds, names and
// literals, and not where it is or what is written around it. Two sources that
// differ in comments, spacing or layout write the same.
func writeAST(b *bytes.Buffer, v reflect.Value) {
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.Type() == commentType {
			return
		}

		if v.IsNil() {
			b.WriteString("nil;")

			return
		}

		writeAST(b, v.Elem())
	case reflect.Struct:
		b.WriteString(v.Type().String())
		b.WriteByte('{')

		for i := range v.NumField() {
			// Obj links an identifier to its declaration, which the parser
			// leaves out here and which is not part of what the code says.
			if f := v.Type().Field(i); !f.IsExported() || f.Name == "Obj" {
				continue
			}

			writeAST(b, v.Field(i))
		}

		b.WriteByte('}')
	case reflect.Slice:
		b.WriteString("[" + strconv.Itoa(v.Len()) + ":")

		for i := range v.Len() {
			writeAST(b, v.Index(i))
		}

		b.WriteByte(']')
	case reflect.String:
		b.WriteString(strconv.Quote(v.String()) + ";")
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if v.Type() != posType {
			b.WriteString(strconv.FormatInt(v.Int(), 10) + ";")
		}
	case reflect.Bool:
		b.WriteString(strconv.FormatBool(v.Bool()) + ";")
	default:
	}
}

// hashNode returns the hash of the syntax tree of n.
func hashNode(n ast.Node) string {
	var b bytes.Buffer

	writeAST(&b, reflect.ValueOf(n))

	sum := sha256.Sum256(b.Bytes())

	return hex.EncodeToString(sum[:])
}

// directive reports whether a comment is one the compiler or the linker reads,
// whose text is code in all but name: go:embed and go:linkname, go:noinline,
// cgo's export. go:generate runs nothing in a build.
func directive(text string) bool {
	switch {
	case strings.HasPrefix(text, "//go:generate"):
		return false
	case strings.HasPrefix(text, "//go:"), strings.HasPrefix(text, "//export "):
		return true
	}

	return false
}

// outputComment matches the text of the comment that says what an example
// prints, as "go test" reads it.
var outputComment = regexp.MustCompile(`(?i)^[[:space:]]*(unordered )?output:`)

// exampleOutput returns the output comment of fn, a function of file f, or ""
// if it has none or cannot be an example. It is the last comment of the body,
// if that one is an output comment at all.
func exampleOutput(f *ast.File, fn *ast.FuncDecl) string {
	if fn.Recv != nil || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Example") {
		return ""
	}

	var last *ast.CommentGroup

	for _, group := range f.Comments {
		if group.Pos() >= fn.Body.Pos() && group.End() <= fn.Body.End() {
			last = group
		}
	}

	if last == nil {
		return ""
	}

	text := last.Text()

	m := outputComment.FindStringSubmatchIndex(text)
	if m == nil {
		return ""
	}

	// Whether the lines may come in any order, and what is to be printed, less
	// the space around it that "go test" does not compare.
	return fmt.Sprintf("output %t %q", m[2] >= 0, strings.TrimSpace(text[m[1]:]))
}

// summarize parses src, the source of the Go file at path, and hashes it in
// parts: every keyed function by itself, and the rest as the file's global part.
//
// A function's hash covers its declaration, its directives, the output an
// example is to print, and what the file imports, since an import decides what
// a name in the function stands for. Blank imports are in the global part: they
// run code no function names.
func summarize(path string, src []byte) (*fileSummary, error) {
	fset := token.NewFileSet()

	f, err := parser.ParseFile(fset, path, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("failed to parse %s: %w", path, err)
	}

	var global, imports bytes.Buffer

	for _, imp := range f.Imports {
		name := ""
		if imp.Name != nil {
			name = imp.Name.Name
		}

		line := name + " " + imp.Path.Value + "\n"

		if name == "_" {
			global.WriteString("import " + line)
		} else {
			imports.WriteString(line)
		}
	}

	importsHash := sha256.Sum256(imports.Bytes())

	// keyed is a function with a key of its own, and the range of the file that
	// is its: its doc comment, whose directives are its, to its end.
	type keyed struct {
		decl       *ast.FuncDecl
		key        string
		start, end token.Pos
	}

	funcs := make([]keyed, 0, len(f.Decls))

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}

		key, ok := FuncKey(f, fn)
		if !ok {
			continue
		}

		start := fn.Pos()
		if fn.Doc != nil {
			start = fn.Doc.Pos()
		}

		funcs = append(funcs, keyed{fn, key, start, fn.End()})
	}

	directives := make([][]string, len(funcs))

	for _, group := range f.Comments {
		for _, c := range group.List {
			if !directive(c.Text) {
				continue
			}

			// A directive inside a keyed function is part of its hash, any
			// other is global.
			owner := slices.IndexFunc(funcs, func(k keyed) bool { return c.Pos() >= k.start && c.End() <= k.end })
			if owner < 0 {
				global.WriteString("directive " + c.Text + "\n")

				continue
			}

			directives[owner] = append(directives[owner], c.Text)
		}
	}

	sum := &fileSummary{funcs: make(map[string][]string)}

	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue
			}

			writeAST(&global, reflect.ValueOf(d))
		case *ast.FuncDecl:
			i := slices.IndexFunc(funcs, func(k keyed) bool { return k.decl == d })
			if i < 0 {
				writeAST(&global, reflect.ValueOf(d))

				continue
			}

			// The method set is global: a method that appears or disappears
			// changes what interfaces the type satisfies.
			if d.Recv != nil {
				_, ptr := d.Recv.List[0].Type.(*ast.StarExpr)
				fmt.Fprintf(&global, "method %s %v\n", funcs[i].key, ptr)
			}

			var fb bytes.Buffer

			fb.WriteString(hex.EncodeToString(importsHash[:]))
			fb.WriteString(hashNode(d))

			sorted := slices.Clone(directives[i])
			slices.Sort(sorted)
			fb.WriteString(strings.Join(sorted, "\n"))
			fb.WriteString(exampleOutput(f, d))

			h := sha256.Sum256(fb.Bytes())
			sum.funcs[funcs[i].key] = append(sum.funcs[funcs[i].key], hex.EncodeToString(h[:]))
		}
	}

	if global.Len() > 0 {
		g := sha256.Sum256(global.Bytes())
		sum.global = hex.EncodeToString(g[:])
	}

	return sum, nil
}
