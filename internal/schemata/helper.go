package schemata

import (
	"bytes"
	"fmt"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// Runtime package. The helpers the rewritten code calls, and the variable that
// holds the active mutant, live in a package of their own that exists only in
// the overlay: <module>/internal/gomurt. An imported package is initialized
// before the importing one, so the active mutant is known before any package
// variable of the mutated package is initialized, however its initializer
// reaches a mutated site (through an interface or a function value as well).
const (
	runtimeDir  = "internal/gomurt"
	runtimeName = "gomurt"
	// rtAlias is how the rewritten files refer to the runtime package.
	rtAlias = "gomuRT"
)

// opCodes are the operators the helpers can select at run time. The helper
// source and the rewritten code use the numeric values of go/token, so the two
// cannot drift apart.
var opCodes = []struct {
	name string
	tok  token.Token
}{
	{"ADD", token.ADD}, {"SUB", token.SUB}, {"MUL", token.MUL},
	{"QUO", token.QUO}, {"REM", token.REM},
	{"AND", token.AND}, {"OR", token.OR}, {"XOR", token.XOR},
	{"ANDNOT", token.AND_NOT}, {"SHL", token.SHL}, {"SHR", token.SHR},
	{"EQL", token.EQL}, {"NEQ", token.NEQ}, {"LSS", token.LSS},
	{"LEQ", token.LEQ}, {"GTR", token.GTR}, {"GEQ", token.GEQ},
}

// opName returns the runtime constant that stands for tok, as the rewritten
// code spells it.
func opName(tok token.Token) (string, bool) {
	for _, op := range opCodes {
		if op.tok == tok {
			return rtAlias + "." + op.name, true
		}
	}

	return "", false
}

// helperBody is the part of the helper file that does not depend on the plan.
//
// Every function evaluates its operands exactly once, in argument order. The
// short-circuit operators are not here: they are written inline at the site.
const helperBody = `
type Int interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}

type Num interface {
	Int | ~float32 | ~float64 | ~complex64 | ~complex128
}

type Ord interface {
	Int | ~float32 | ~float64 | ~string
}

// Op returns the operator the site with the variants lo..hi has right now.
// The test for a recording run (Active < 0) shares the branch with the one
// for a variant of the site, so the common case costs one more compare.
func Op(lo, hi, orig int) int {
	if Active >= lo && Active <= hi || Active < 0 {
		return op(lo, orig)
	}

	return orig
}

//go:noinline
func op(lo, orig int) int {
	pass(lo)

	if Active < 0 {
		return orig
	}

	return int(Mut[Active])
}

// Hit marks one pass over the site with the variants lo..hi.
func Hit(lo, hi int) {
	if Active >= lo && Active <= hi || Active < 0 {
		pass(lo)
	}
}

// HitB is Hit for a condition, of which it is the first operand.
func HitB(lo, hi int) bool {
	if Active >= lo && Active <= hi || Active < 0 {
		pass(lo)
	}

	return true
}

// Is reports whether the variant id is on, and marks one pass over it.
func Is(id int) bool {
	if Active == id || Active < 0 {
		return is(id)
	}

	return false
}

//go:noinline
func is(id int) bool {
	pass(id)

	return Active == id
}

func ArithI[T Int](op int, x, y T) T {
	switch op {
	case SUB:
		return x - y
	case MUL:
		return x * y
	case QUO:
		return x / y
	case REM:
		return x % y
	}

	return x + y
}

func ArithN[T Num](op int, x, y T) T {
	switch op {
	case SUB:
		return x - y
	case MUL:
		return x * y
	case QUO:
		return x / y
	}

	return x + y
}

func Bit[T Int](op int, x, y T) T {
	switch op {
	case OR:
		return x | y
	case XOR:
		return x ^ y
	case ANDNOT:
		return x &^ y
	}

	return x & y
}

func Shift[T, S Int](op int, x T, y S) T {
	if op == SHR {
		return x >> y
	}

	return x << y
}

func CmpO[T Ord](op int, x, y T) bool {
	switch op {
	case NEQ:
		return x != y
	case LSS:
		return x < y
	case LEQ:
		return x <= y
	case GTR:
		return x > y
	case GEQ:
		return x >= y
	}

	return x == y
}

func CmpE[T comparable](op int, x, y T) bool {
	if op == NEQ {
		return x != y
	}

	return x == y
}

func Neg[T Num](id int, x T) T {
	if Active == id || Active < 0 {
		return neg(id, x)
	}

	return -x
}

//go:noinline
func neg[T Num](id int, x T) T {
	pass(id)

	if Active == id {
		return x
	}

	return -x
}

func Sel[T any](id int, orig, alt T) T {
	if Active == id || Active < 0 {
		return sel(id, orig, alt)
	}

	return orig
}

//go:noinline
func sel[T any](id int, orig, alt T) T {
	pass(id)

	if Active == id {
		return alt
	}

	return orig
}

func Err(id int, err error) error {
	if Active == id || Active < 0 {
		return fail(id, err)
	}

	return err
}

//go:noinline
func fail(id int, err error) error {
	pass(id)

	if Active == id {
		return nil
	}

	return err
}
`

// backend is the part of the runtime package that reads the environment and
// writes the record. It needs packages the type checker does not have to see,
// so the checked form has stubs instead (see checkBackend).
//
// A run is in one of three modes. With neither variable set, or with a value
// of another build, Active is 0 and the original program runs. GOMU_ACTIVE is
// "<nonce>:<id>[:<limit>]" and switches mutant id on; limit, if given, is how
// many times the mutant's site may be passed before the process exits with
// LoopExitCode. GOMU_RECORD is "<nonce>:<file>" and sets Active to -1, which
// switches no mutant but writes down, in file, which sites the program passes:
//
//	S                 the runtime started recording
//	N <key> <count>   key has been passed count times, written at each power of 2
//	T <key>           key was passed from a test (or example)
//	G <key>           key was passed from outside any test: init, TestMain, or
//	                  a goroutine
//
// Each line is written as it happens, so that a test that calls os.Exit, or a
// process that is killed, leaves a record of what it did until then.
const backend = `import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const nonce = %[1]q

// Active is the ID of the one mutant that is switched on; 0 runs the original
// program, and -1 records the sites that are passed.
var Active = start()

var (
	limit, ticks int64
	rec          *recorder
)

func start() int {
	if n, file, ok := strings.Cut(os.Getenv("GOMU_RECORD"), ":"); ok && n == nonce {
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err == nil {
			rec = &recorder{f: f, count: make([]int64, %[2]d), seen: make([]uint32, %[2]d)}
			_, _ = f.WriteString("S\n")

			return -1
		}
	}

	n, rest, ok := strings.Cut(os.Getenv("GOMU_ACTIVE"), ":")
	if !ok || n != nonce {
		return 0
	}

	id, lim, _ := strings.Cut(rest, ":")

	i, err := strconv.Atoi(id)
	if err != nil || i < 0 {
		return 0
	}

	limit, _ = strconv.ParseInt(lim, 10, 64)

	return i
}

// pass marks one pass over the site key: it is written down while recording,
// and counted against the limit while a mutant of the site is on.
//go:noinline
func pass(key int) {
	if Active < 0 {
		rec.hit(key)

		return
	}

	if n := atomic.AddInt64(&ticks, 1); limit > 0 && n > limit {
		_, _ = os.Stderr.WriteString("%[3]s (" + strconv.FormatInt(n, 10) + " passes)\n")
		os.Exit(%[4]d)
	}
}

type recorder struct {
	mu    sync.Mutex
	f     *os.File
	count []int64
	seen  []uint32
}

func (r *recorder) hit(key int) {
	if key <= 0 || key >= len(r.count) {
		return
	}

	n := atomic.AddInt64(&r.count[key], 1)
	if n&(n-1) == 0 {
		r.write("N " + strconv.Itoa(key) + " " + strconv.FormatInt(n, 10))
	}

	// Looking at the stack is slow, so a hot site is looked at a few times
	// and then now and then.
	if n > 16 && n&255 != 0 {
		return
	}

	bit, name := uint32(1), "T "
	if !inTest() {
		bit, name = 2, "G "
	}

	for {
		old := atomic.LoadUint32(&r.seen[key])
		if old&bit != 0 {
			return
		}

		if atomic.CompareAndSwapUint32(&r.seen[key], old, old|bit) {
			r.write(name + strconv.Itoa(key))

			return
		}
	}
}

func (r *recorder) write(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	_, _ = r.f.WriteString(line + "\n")
}

// inTest reports whether the caller runs on behalf of a test or an example,
// which is when the testing package is on its stack.
func inTest() bool {
	var pcs [96]uintptr

	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs[:])])

	for {
		f, more := frames.Next()
		if f.Function == "testing.tRunner" || f.Function == "testing.runExample" {
			return true
		}

		if !more {
			return false
		}
	}
}

`

// stub is what the checked form has instead of backend.
const stub = `var Active int

func pass(key int) {}

`

// runtimeSource returns the source of the runtime package. opTable maps a
// mutant ID to the operator it selects, and ids is the number of IDs. nonce
// ties a build to the runs meant for it: GOMU_ACTIVE and GOMU_RECORD carry it,
// and a value with another nonce, such as one inherited from an outer gomu
// run, selects nothing. With forCheck the part that reads the environment, and
// so imports packages, is left out: go/types only needs the declarations.
func runtimeSource(opTable map[int]token.Token, nonce string, ids int, forCheck bool) []byte {
	var b bytes.Buffer

	// The helpers are generic; the constraint lifts the language version of
	// the file in a module that predates generics.
	b.WriteString("//go:build " + genericsVersion + "\n\n")
	b.WriteString("// Code generated by gomu; DO NOT EDIT.\n\n")
	b.WriteString("package " + runtimeName + "\n\n")

	if forCheck {
		b.WriteString(stub)
	} else {
		fmt.Fprintf(&b, backend, nonce, ids+1, LoopMessage, LoopExitCode)
	}

	b.WriteString("const (\n")

	for _, op := range opCodes {
		fmt.Fprintf(&b, "\t%s = %d\n", op.name, int(op.tok))
	}

	b.WriteString(")\n\n")

	b.WriteString("var Mut = [...]uint8{\n\t0: 0,\n")

	keys := make([]int, 0, len(opTable))
	for id := range opTable {
		keys = append(keys, id)
	}

	slices.Sort(keys)

	for _, id := range keys {
		name, _ := opName(opTable[id])
		b.WriteString("\t" + strconv.Itoa(id) + ": " + strings.TrimPrefix(name, rtAlias+".") + ",\n")
	}

	b.WriteString("}\n")
	b.WriteString(helperBody)

	return b.Bytes()
}
