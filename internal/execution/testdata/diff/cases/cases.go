// Package cases has case values, which are switched at run time in place.
package cases

// Name is a named string type.
type Name string

// Kind has case values of a string tag, as the usage code of a flag set does.
func Kind(s string) string {
	switch s {
	case "bool", "boolfunc":
		return ""
	case "count":
		return "n"
	}

	return s
}

// Named has case values of a named string type and of integers.
func Named(n Name, i int) int {
	switch n {
	case "a":
		return 1
	}

	switch i {
	case 3:
		return 2
	case 5:
		return 3
	}

	return 0
}

// Types has a type switch, whose case values are types.
func Types(v any) int {
	switch v.(type) {
	case int:
		return 1
	case [2]string:
		return 2
	}

	return 0
}
