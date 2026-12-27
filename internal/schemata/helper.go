package schemata

import (
	"bytes"
	"fmt"
	"go/token"
	"maps"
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

	if Active < 0 {
		return watched(lo, orig)
	}

	return orig
}

//go:noinline
func op(lo, orig int) int {
	pass(lo)

	if Active < 0 {
		return watched(lo, orig)
	}

	return int(Mut[Active])
}

// watched is orig, or where variants of the site at lo are compared in its
// helper a negative number that holds lo and orig.
func watched(lo, orig int) int {
	if len(Watch[lo]) > 0 {
		return -(lo<<7 | orig)
	}

	return orig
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
	if op < 0 {
		return seeArithI(-op, x, y)
	}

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
	if op < 0 {
		return seeArithN(-op, x, y)
	}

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
	if op < 0 {
		return seeBit(-op, x, y)
	}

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
	if op < 0 {
		return seeShift(-op, x, y)
	}

	if op == SHR {
		return x >> y
	}

	return x << y
}

func CmpO[T Ord](op int, x, y T) bool {
	if op < 0 {
		return seeCmpO(-op, x, y)
	}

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

	if Active < 0 && len(Watch[id]) > 0 && !same(x, -x) {
		differ(id)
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

	if Active < 0 && len(Watch[id]) > 0 && err != nil {
		differ(id)
	}

	return err
}

// The see functions are the helpers above for a recording run: each writes down
// the variants of the site whose value is not the original's, and returns the
// original's. code is what watched made.

func seeArithI[T Int](code int, x, y T) T {
	lo, orig := code>>7, code&127

	for _, id := range Watch[lo] {
		alt := int(Mut[id])

		// A division by zero panics, which is told apart from any value before
		// it happens.
		if y == 0 && (orig == QUO || orig == REM || alt == QUO || alt == REM) || ArithI(alt, x, y) != ArithI(orig, x, y) {
			differ(id)
		}
	}

	return ArithI(orig, x, y)
}

func seeArithN[T Num](code int, x, y T) T {
	lo, orig := code>>7, code&127

	for _, id := range Watch[lo] {
		if !same(ArithN(int(Mut[id]), x, y), ArithN(orig, x, y)) {
			differ(id)
		}
	}

	return ArithN(orig, x, y)
}

func seeBit[T Int](code int, x, y T) T {
	lo, orig := code>>7, code&127

	for _, id := range Watch[lo] {
		if Bit(int(Mut[id]), x, y) != Bit(orig, x, y) {
			differ(id)
		}
	}

	return Bit(orig, x, y)
}

func seeShift[T, S Int](code int, x T, y S) T {
	lo, orig := code>>7, code&127

	// A negative count panics whichever way it shifts.
	for _, id := range Watch[lo] {
		if y >= 0 && Shift(int(Mut[id]), x, y) != Shift(orig, x, y) {
			differ(id)
		}
	}

	return Shift(orig, x, y)
}

func seeCmpO[T Ord](code int, x, y T) bool {
	lo, orig := code>>7, code&127

	for _, id := range Watch[lo] {
		if CmpO(int(Mut[id]), x, y) != CmpO(orig, x, y) {
			differ(id)
		}
	}

	return CmpO(orig, x, y)
}

// Rec reports whether the run records.
func Rec() bool { return Active < 0 }

// Alt is a mutant and the value the expression around it has with it on.
type Alt struct {
	ID    int
	Value func() bool
}

// Observe writes down the mutants whose expression does not give the value orig
// gives, or panics, as all do where orig panics. It reports
// false, so that the expression is evaluated after it.
//
//go:noinline
func Observe(orig func() bool, alts ...Alt) bool {
	want, ok := try(orig)

	for _, a := range alts {
		if known(a.ID) {
			continue
		}

		if got, alive := try(a.Value); !ok || !alive || got != want {
			differ(a.ID)
		}
	}

	return false
}

// try returns the value of f, and false where it panics.
func try(f func() bool) (v, ok bool) {
	defer func() {
		// Only a panic of f is recovered, not one the caller is unwinding.
		if !ok {
			_ = recover()
		}
	}()

	return f(), true
}

// Logic returns x, the first operand of the && or || at lo, and while
// recording writes down the mutants that x tells apart from the original. y is
// the second operand where evaluating it does nothing else, and nil where it
// may.
func Logic(lo int, and, x bool, y func() bool) bool {
	if Active < 0 {
		logic(lo, and, x, y)
	}

	return x
}

//go:noinline
func logic(lo int, and, x bool, y func() bool) {
	// x alone settles || when it is true, and && when it is false.
	settles := x != and

	for _, id := range Watch[lo] {
		if known(id) {
			continue
		}

		// Where the original evaluates y and the mutant does not, or the other
		// way round, a y that may do something makes them differ.
		differs := false

		switch kinds[id] {
		case kindLeft:
			if !settles {
				v, ok := second(y)
				differs = !ok || v != x
			}
		case kindCompare:
			if settles {
				v, ok := second(y)
				differs = !ok || (and && x == v || !and && x != v) != x
			}
		case kindSwap:
			v, ok := second(y)
			differs = !ok || v != x
		}

		if differs {
			differ(id)
		}
	}
}

// second returns the value of y, and false where it cannot be evaluated or
// panics.
func second(y func() bool) (bool, bool) {
	if y == nil {
		return false, false
	}

	return try(y)
}
`

// backend is the part of the runtime package that reads the environment and
// writes the record. It needs packages the type checker does not have to see,
// so the checked form has stubs instead (see checkBackend).
//
// A run is in one of three modes. With neither variable set, or with a value
// of another build, Active is 0 and the original program runs. GOMU_ACTIVE is
// "<nonce>:<id>[:<limit>[:<file>]]" and switches mutant id on; limit, if given,
// is how many times the mutant's site may be passed before the process exits
// with LoopExitCode, and file is made at the first pass, so that a run can say
// whether it got to the mutant. GOMU_RECORD is "<nonce>[!<below>]:<file>" and
// sets Active to -1, which switches no mutant but writes down, in file, which
// sites the program passes; with below, the first process ends after it wrote an
// A line of a key below that:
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
//	<pid> D <id>             the expression of the mutant id had another value
//	                         than the original's (see Plan.Compared)
//
// A key is a site of a mutant or, above the keys of the mutants (see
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
	// reached is the file to make at the first pass of the mutant's site, or "".
	reached string
	rec     *recorder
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
			rec = &recorder{f: f, pid: strconv.Itoa(os.Getpid()) + " ", count: make([]int64, %[2]d), hot: make([]uint32, %[2]d), differed: make([]uint32, %[2]d), seen: map[seenKey]bool{}}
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

	lim, reached, _ = strings.Cut(lim, ":")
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

	n := atomic.AddInt64(&ticks, 1)
	if n == 1 && reached != "" {
		_ = os.WriteFile(reached, nil, 0o600)
	}

	if limit > 0 && n > limit {
		_, _ = os.Stderr.WriteString("%[3]s (" + strconv.FormatInt(n, 10) + " passes)\n")
		os.Exit(%[4]d)
	}
}

// differ writes down that the mutant id gave another value than the original.
// Which test saw it does not matter: such a mutant runs like any other.
func differ(id int) {
	if !known(id) {
		rec.write("D " + strconv.Itoa(id))
		atomic.StoreUint32(&rec.differed[id], 1)
	}
}

// known reports whether that is written.
func known(id int) bool { return atomic.LoadUint32(&rec.differed[id]) != 0 }

// same reports whether two values have the same bits, which tells -0 from 0 and
// takes a NaN for itself.
func same[T any](a, b T) bool {
	n := unsafe.Sizeof(a)

	return string(unsafe.Slice((*byte)(unsafe.Pointer(&a)), n)) == string(unsafe.Slice((*byte)(unsafe.Pointer(&b)), n))
}

type recorder struct {
	mu    sync.Mutex
	f     *os.File
	pid   string
	count []int64
	hot   []uint32
	// differed is set for the mutant IDs whose D line is written.
	differed []uint32
	seen     map[seenKey]bool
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

func differ(id int) {}

func known(id int) bool { return false }

func same[T any](a, b T) bool { return false }

`

// valueTables is what the runtime package needs to compare values.
type valueTables struct {
	// watch maps the first ID of a site, or for a returned error its own, to
	// the variants compared there, and kinds each of them to how.
	watch map[int][]int
	kinds map[int]int
}

// runtimeSource returns the source of the runtime package. opTable maps a
// mutant ID to the operator it selects, and numKeys is the highest key, which
// is no less than the highest mutant ID. nonce
// ties a build to the runs meant for it: GOMU_ACTIVE and GOMU_RECORD carry it,
// and a value with another nonce, such as one inherited from an outer gomu
// run, selects nothing. With forCheck the part that reads the environment, and
// so imports packages, is left out: go/types only needs the declarations.
func runtimeSource(opTable map[int]token.Token, values valueTables, nonce string, numKeys int, forCheck bool) []byte {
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
	values.write(&b)
	b.WriteString(helperBody)

	return b.Bytes()
}

// write writes the declarations of the tables.
func (v valueTables) write(b *bytes.Buffer) {
	fmt.Fprintf(b, "const (\n\tkindLeft = %d\n\tkindCompare = %d\n\tkindSwap = %d\n)\n\n",
		kindLeft, kindCompare, kindSwap)
	b.WriteString("var Watch = map[int][]int{\n")

	for _, lo := range slices.Sorted(maps.Keys(v.watch)) {
		fmt.Fprintf(b, "\t%d: {", lo)

		for _, id := range v.watch[lo] {
			fmt.Fprintf(b, "%d,", id)
		}

		b.WriteString("},\n")
	}

	b.WriteString("}\n\nvar kinds = map[int]int{\n")

	for _, id := range slices.Sorted(maps.Keys(v.kinds)) {
		fmt.Fprintf(b, "\t%d: %d,\n", id, v.kinds[id])
	}

	b.WriteString("}\n")
}
