package multi

import "runtime"

func line() int {
	_, _, l, _ := runtime.Caller(1)

	return l
}
