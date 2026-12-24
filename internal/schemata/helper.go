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

// Fn marks entering the function with the key, which is a key of the functions
// the plan lists. It does nothing unless the run records.
func Fn(key int) {
	if Active < 0 {
		pass(key)
	}
}

// OpQ is Op for a site that marks its passes itself, with Hit or HitB.
func OpQ(lo, hi, orig int) int {
	if Active >= lo && Active <= hi {
		return int(Mut[Active])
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
// LoopExitCode. GOMU_RECORD is "<nonce>[!<below>]:<file>" and sets Active to -1,
// which switches no mutant but writes down, in file, which sites the program
// passes; with below, the first process ends after it wrote an A line of a key
// below that:
//
//	<pid> S                  the process started recording
//	<pid> N <key> <count>    key has been passed count times, written at each
//	                         power of 4
//	<pid> U <key> <unit>     key was passed on behalf of the test, example or
//	                         fuzz target unit
//	<pid> G <key>            key was passed from outside any test: init,
//	                         TestMain, or a goroutine
//	<pid> A <key>            key was passed from a test that is not named after
//	                         its unit, such as a subtest written in a helper
//	<pid> H <key>            key was passed so often that nobody looks at who
//	                         passes it any more
//
// A key is a site of a mutant, or, above the keys of the mutants (see
// Plan.Funcs), the entry into a function of the package.
//
// The unit is read from the stack: the outermost function of the module that
// the testing package calls. The first line is the process the run started,
// and lines of other pids are its descendants'.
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
	"unsafe"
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
	n, file, ok := strings.Cut(os.Getenv("GOMU_RECORD"), ":")

	n, below, _ := strings.Cut(n, "!")
	if ok && n == nonce {
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
		if err == nil {
			// Only the process the run started stops itself: the first to
			// write.
			info, statErr := f.Stat()
			rec = &recorder{f: f, pid: strconv.Itoa(os.Getpid()) + " ", count: make([]int64, %[2]d), hot: make([]uint32, %[2]d), seen: map[seenKey]bool{}}
			_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + " S\n")

			if statErr == nil && info.Size() == 0 {
				rec.stopBelow, _ = strconv.Atoi(below)
			}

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
	pid   string
	count []int64
	hot   []uint32
	seen  map[seenKey]bool
	// stopBelow ends the process at the first key below it that is passed
	// from a test whose unit is not known.
	stopBelow int
}

type seenKey struct {
	key  int
	unit string
}

// hotAfter is how often a site is looked at before it is called hot.
const hotAfter = 4096

func (r *recorder) hit(key int) {
	if key <= 0 || key >= len(r.count) {
		return
	}

	n := atomic.AddInt64(&r.count[key], 1)
	if n > 1 && n&(n-1) == 0 && uint64(n)&0xAAAAAAAAAAAAAAAA == 0 {
		r.write("N " + strconv.Itoa(key) + " " + strconv.FormatInt(n, 10))
	}

	// Looking at the stack is slow. A site that is passed this often is no
	// longer looked at, and counts as passed by everyone.
	if n > hotAfter {
		if atomic.CompareAndSwapUint32(&r.hot[key], 0, 1) {
			r.write("H " + strconv.Itoa(key))
		}

		return
	}

	tag, unit := who()

	r.mu.Lock()

	k := seenKey{key, tag + unit}
	if r.seen[k] {
		r.mu.Unlock()

		return
	}

	r.seen[k] = true

	r.mu.Unlock()

	line := tag + " " + strconv.Itoa(key)
	if unit != "" {
		line += " " + unit
	}

	r.write(line)

	if tag == "A" && key < r.stopBelow {
		os.Exit(%[5]d)
	}
}

func (r *recorder) write(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	_, _ = r.f.WriteString(r.pid + line + "\n")
}

// who says on whose behalf the caller runs: "U" and the unit it is part of,
// "G" if it is not part of any test, or "A" if it is part of a test whose unit
// cannot be told from the stack.
func who() (string, string) {
	var pcs [128]uintptr

	n := runtime.Callers(3, pcs[:])

	// Naming the functions of a stack takes far longer than taking it, and
	// most passes come from a stack that was seen before.
	stack := unsafe.Slice((*byte)(unsafe.Pointer(&pcs[0])), n*int(unsafe.Sizeof(pcs[0])))

	stacksMu.RLock()
	by, ok := stacks[string(stack)]
	stacksMu.RUnlock()

	if ok {
		return by.tag, by.unit
	}

	by.tag, by.unit = name(pcs[:n])

	stacksMu.Lock()
	stacks[string(stack)] = by
	stacksMu.Unlock()

	return by.tag, by.unit
}

type passer struct{ tag, unit string }

var (
	stacksMu sync.RWMutex
	stacks   = map[string]passer{}
)

// name is who for the stack pcs.
func name(pcs []uintptr) (string, string) {
	outer := ""

	for _, pc := range pcs {
		switch fn := functionAt(pc); {
		case fn == "testing.tRunner" || fn == "testing.runExample":
			if u := unitOf(outer); u != "" {
				return "U", u
			}

			return "A", ""
		case fn == "" || strings.HasPrefix(fn, "testing.") || strings.HasPrefix(fn, "reflect.") || strings.HasPrefix(fn, "runtime."):
		default:
			outer = fn
		}
	}

	return "G", ""
}

// functions maps a program counter to the name of its function.
var functions sync.Map

// functionAt returns the name of the function at pc, which runtime.Callers
// returned: it gives every frame, an inlined one too, a counter of its own, so
// that each is named once however many stacks it is part of.
func functionAt(pc uintptr) string {
	if fn, ok := functions.Load(pc); ok {
		return fn.(string)
	}

	f, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	functions.Store(pc, f.Function)

	return f.Function
}

// unitOf returns the test, example or fuzz target the function fn is, or is
// a closure of, or "" if it is none of them.
func unitOf(fn string) string {
	rest := fn[strings.LastIndex(fn, "/")+1:]
	at := -1

	for _, prefix := range []string{".Test", ".Example", ".Fuzz"} {
		if i := strings.Index(rest, prefix); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}

	if at < 0 {
		return ""
	}

	name, _, _ := strings.Cut(rest[at+1:], ".")

	return name
}

`

// stub is what the checked form has instead of backend.
const stub = `var Active int

func pass(key int) {}

`

// runtimeSource returns the source of the runtime package. opTable maps a
// mutant ID to the operator it selects, and numKeys is the number of keys a
// recording run writes down: the mutant IDs and the functions. nonce
// ties a build to the runs meant for it: GOMU_ACTIVE and GOMU_RECORD carry it,
// and a value with another nonce, such as one inherited from an outer gomu
// run, selects nothing. With forCheck the part that reads the environment, and
// so imports packages, is left out: go/types only needs the declarations.
func runtimeSource(opTable map[int]token.Token, nonce string, numKeys int, forCheck bool) []byte {
	var b bytes.Buffer

	// The helpers are generic; the constraint lifts the language version of
	// the file in a module that predates generics.
	b.WriteString("//go:build " + genericsVersion + "\n\n")
	b.WriteString("// Code generated by gomu; DO NOT EDIT.\n\n")
	b.WriteString("package " + runtimeName + "\n\n")

	if forCheck {
		b.WriteString(stub)
	} else {
		fmt.Fprintf(&b, backend, nonce, numKeys+1, LoopMessage, LoopExitCode, RecordStopExitCode)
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
