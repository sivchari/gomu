package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/goccy/go-json/jsontext"
	json "github.com/goccy/go-json/v2"

	"github.com/sivchari/gomu/internal/jsonopt"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/tempdir"
)

// OverlayMutator manages overlay-based mutation without modifying original files.
type OverlayMutator struct {
	baseDir string
	held    *tempdir.Dir
	// parsed is the file MutatedSource changed last. Mutants come file by file,
	// so that keeping one is enough to parse each file about once.
	parsed atomic.Pointer[mutation.Source]
}

// OverlayConfig represents the JSON structure for go build/test -overlay option.
// Note: "Replace" must be capitalized as per Go's overlay specification.
type OverlayConfig struct {
	Replace map[string]string `json:"Replace"` //nolint:tagliatelle // Go overlay spec requires "Replace"
}

// MutationContext holds the context for a single mutation execution.
type MutationContext struct {
	OriginalPath string // Absolute path to the original file
	MutatedPath  string // Path to the mutated file in temp directory
	OverlayPath  string // Path to the overlay.json file
	MutantDir    string // Directory containing this mutant's files
}

// NewOverlayMutator creates a new overlay-based mutator.
func NewOverlayMutator() (*OverlayMutator, error) {
	// Unique although made at once: the clock of some systems ticks only every
	// microsecond.
	held, err := tempdir.New("", fmt.Sprintf("gomu_overlay_%d_", os.Getpid()))
	if err != nil {
		return nil, fmt.Errorf("failed to create overlay base directory: %w", err)
	}

	return &OverlayMutator{
		baseDir: held.Path,
		held:    held,
	}, nil
}

// goTmpDir is the GOTMPDIR of the go commands, removed by Cleanup.
func (om *OverlayMutator) goTmpDir() string {
	return filepath.Join(om.baseDir, "gotmp")
}

// MutatedSource returns the absolute path of mutant's file and its content
// with mutant applied, without touching the disk. Only the code the mutant
// changes is written again, so the lines of the file do not move.
func (om *OverlayMutator) MutatedSource(mutant mutation.Mutant) (originalPath string, mutated []byte, err error) {
	return om.apply(mutant, om.splice)
}

// splice is mutation.ApplyMutantToSourceKeepingLines, parsing src only when it
// is not what was parsed last.
func (om *OverlayMutator) splice(src []byte, path string, mutant mutation.Mutant) ([]byte, error) {
	s := om.parsed.Load()
	if s == nil || !s.Holds(path, src) {
		var err error
		if s, err = mutation.NewSource(path, src); err != nil {
			return nil, err //nolint:wrapcheck // The caller says what failed.
		}

		om.parsed.Store(s)
	}

	return s.Apply(mutant) //nolint:wrapcheck // The caller says what failed.
}

// apply returns mutant's file and its content with mutant applied by
// applyMutant.
func (om *OverlayMutator) apply(mutant mutation.Mutant, applyMutant func([]byte, string, mutation.Mutant) ([]byte, error)) (originalPath string, mutated []byte, err error) {
	originalPath, err = filepath.Abs(mutant.FilePath)
	if err != nil {
		return "", nil, fmt.Errorf("failed to get absolute path: %w", err)
	}

	src, err := os.ReadFile(originalPath)
	if err != nil {
		return "", nil, fmt.Errorf("failed to create mutated file: failed to read source file: %w", err)
	}

	mutated, err = applyMutant(src, originalPath, mutant)
	if err != nil {
		return "", nil, fmt.Errorf("failed to create mutated file: failed to apply mutant: %w", err)
	}

	return originalPath, mutated, nil
}

// PrepareMutation stages the whole file of mutant's package printed again by
// gofmt, with mutant applied, and the overlay.json that substitutes it. The
// engine stages MutatedSource instead, which keeps the lines.
func (om *OverlayMutator) PrepareMutation(mutant mutation.Mutant) (*MutationContext, error) {
	originalPath, mutated, err := om.apply(mutant, mutation.ApplyMutantToSource)
	if err != nil {
		return nil, err
	}

	return om.StageMutation(mutant, originalPath, mutated)
}

// StageMutation writes mutated, the content of originalPath with mutant
// applied (see MutatedSource), and the overlay.json that substitutes it.
func (om *OverlayMutator) StageMutation(mutant mutation.Mutant, originalPath string, mutated []byte) (*MutationContext, error) {
	// Create unique directory for this mutant
	mutantDir := filepath.Join(om.baseDir, fmt.Sprintf("mutant_%s", mutant.ID))
	if err := os.MkdirAll(mutantDir, 0750); err != nil {
		return nil, fmt.Errorf("failed to create mutant directory: %w", err)
	}

	mutatedPath := filepath.Join(mutantDir, filepath.Base(mutant.FilePath))

	if err := os.WriteFile(mutatedPath, mutated, 0600); err != nil {
		os.RemoveAll(mutantDir)

		return nil, fmt.Errorf("failed to create mutated file: failed to write mutated file: %w", err)
	}

	// Generate overlay.json
	overlayPath := filepath.Join(mutantDir, "overlay.json")

	if err := om.generateOverlayJSON(originalPath, mutatedPath, overlayPath); err != nil {
		os.RemoveAll(mutantDir)

		return nil, fmt.Errorf("failed to generate overlay.json: %w", err)
	}

	return &MutationContext{
		OriginalPath: originalPath,
		MutatedPath:  mutatedPath,
		OverlayPath:  overlayPath,
		MutantDir:    mutantDir,
	}, nil
}

// CleanupMutation removes temporary files for a single mutation.
func (om *OverlayMutator) CleanupMutation(ctx *MutationContext) error {
	if ctx == nil || ctx.MutantDir == "" {
		return nil
	}

	if err := os.RemoveAll(ctx.MutantDir); err != nil {
		return fmt.Errorf("failed to cleanup mutant directory: %w", err)
	}

	return nil
}

// Cleanup removes all temporary files.
func (om *OverlayMutator) Cleanup() error {
	if err := om.held.Remove(); err != nil {
		return fmt.Errorf("failed to cleanup overlay directory: %w", err)
	}

	return nil
}

// generateOverlayJSON creates the overlay.json file for go build/test.
func (om *OverlayMutator) generateOverlayJSON(originalPath, mutatedPath, overlayPath string) error {
	config := OverlayConfig{
		Replace: map[string]string{
			originalPath: mutatedPath,
		},
	}

	data, err := json.Marshal(config, jsonopt.Write, jsontext.WithIndent("  "))
	if err != nil {
		return fmt.Errorf("failed to marshal overlay config: %w", err)
	}

	if err := os.WriteFile(overlayPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write overlay.json: %w", err)
	}

	return nil
}
