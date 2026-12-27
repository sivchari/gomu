package execution

import (
	"runtime"
	"strconv"
	"time"
)

// cpuEnv names the environment variable that gives a test process the CPU
// seconds it may use.
const cpuEnv = "GOMU_CPU_LIMIT"

// cpuBound returns the environment entry that, on Linux, has the kernel end a
// test process that still loops once the gomu that would kill it at limit is
// gone. It gives every CPU for all of that time, which no process reaches while
// gomu lives.
func cpuBound(limit time.Duration) string {
	seconds := int64((limit+testTimeoutMargin)/time.Second) * int64(runtime.NumCPU())

	return cpuEnv + "=" + strconv.FormatInt(seconds, 10)
}

// cpuSource returns the import and the declarations that, added to the memory
// watcher on goos, apply cpuEnv, or two empty strings for any goos but Linux.
// Linux sends SIGKILL at the hard limit, whereas macOS only sends SIGXCPU,
// which the Go runtime drops. There is no timer in them, so a deadlock is still
// reported.
func cpuSource(goos string) (imports, decls string) {
	if goos != "linux" {
		return "", ""
	}

	return "import gomusyscall \"syscall\"\n", `
var _ = gomuBoundCPU()

func gomuBoundCPU() (none struct{}) {
	seconds, err := gomustrconv.ParseUint(gomuos.Getenv("` + cpuEnv + `"), 10, 32)

	// A limit that is already tighter stays.
	var limit gomusyscall.Rlimit
	if err != nil || gomusyscall.Getrlimit(gomusyscall.RLIMIT_CPU, &limit) != nil || limit.Cur <= seconds {
		return
	}

	limit.Cur, limit.Max = seconds, seconds
	_ = gomusyscall.Setrlimit(gomusyscall.RLIMIT_CPU, &limit)

	return
}
`
}
