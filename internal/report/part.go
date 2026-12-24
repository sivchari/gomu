package report

// Part says which part of a run that is split over several machines a report
// covers, and what "gomu merge" compares before it puts parts together.
type Part struct {
	// Index is from 1 to Count.
	Index int `json:"index"`
	Count int `json:"count"`

	// The rest up to FailedDirs describes the whole run, and so is the same in
	// every part of it.

	// Gomu identifies the gomu that ran.
	Gomu string `json:"gomu"`
	// Commit is the commit that was checked out; empty without git.
	Commit string `json:"commit,omitempty"`
	// Options are those that can change a verdict.
	Options  string   `json:"options"`
	TestArgs []string `json:"testArgs,omitempty"`
	// Mutants is how many mutants the whole run has, and MutantsHash what they
	// are.
	Mutants     int    `json:"mutants"`
	MutantsHash string `json:"mutantsHash"`
	// CodeHash covers what the verdicts depend on: the sources, tests and
	// testdata of the mutated packages, what they are built with and the Go
	// toolchain.
	CodeHash     string `json:"codeHash"`
	ChangedLines bool   `json:"changedLines,omitempty"`
	AllMutants   bool   `json:"allMutants,omitempty"`
	// Unmutated is the number of files whose mutants could not be generated,
	// and LeftOut the number of mutants the skip rules and //gomu:ignore keep
	// out.
	Unmutated int `json:"unmutated,omitempty"`
	LeftOut   int `json:"leftOut,omitempty"`
	// Nothing is what a run without any file or changed line to mutate says;
	// empty otherwise.
	Nothing string `json:"nothing,omitempty"`

	// FailedDirs are the packages, relative to the module root, whose tests did
	// not pass in this part.
	FailedDirs []string `json:"failedDirs,omitempty"`
}
