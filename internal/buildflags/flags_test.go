package buildflags

import (
	"reflect"
	"testing"
)

func TestBuild(t *testing.T) {
	tests := []struct {
		name     string
		testArgs []string
		want     []string
	}{
		{
			name:     "no args",
			testArgs: nil,
			want:     nil,
		},
		{
			name:     "test-only flag alone",
			testArgs: []string{"-short"},
			want:     nil,
		},
		{
			name:     "test-only flags with separate run value",
			testArgs: []string{"-short", "-race", "-run", "^TestUnit"},
			want:     []string{"-race"},
		},
		{
			name:     "tags with equals form",
			testArgs: []string{"-tags=integration"},
			want:     []string{"-tags=integration"},
		},
		{
			name:     "tags with separate value form",
			testArgs: []string{"-tags", "integration"},
			want:     []string{"-tags", "integration"},
		},
		{
			name:     "double dash boolean flag",
			testArgs: []string{"--race"},
			want:     []string{"--race"},
		},
		{
			name:     "double dash value flag with equals",
			testArgs: []string{"--tags=integration"},
			want:     []string{"--tags=integration"},
		},
		{
			name:     "value flag at end of slice with no following value",
			testArgs: []string{"-tags"},
			want:     []string{"-tags"},
		},
		{
			name:     "mixed build and test flags preserve build order",
			testArgs: []string{"-v", "-tags=integration", "-race", "-count=1"},
			want:     []string{"-v", "-tags=integration", "-race"},
		},
		{
			name:     "non-flag positional value between flags is ignored",
			testArgs: []string{"-run", "TestFoo", "-msan"},
			want:     []string{"-msan"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Build(tt.testArgs)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Build(%v) = %v, want %v", tt.testArgs, got, tt.want)
			}
		})
	}
}

func TestDiscovery(t *testing.T) {
	tests := []struct {
		name     string
		testArgs []string
		want     []string
	}{
		{"no args", nil, nil},
		{"tags equals form", []string{"-tags=unit"}, []string{"-tags=unit"}},
		{"tags separate form", []string{"-tags", "unit", "-count=1"}, []string{"-tags", "unit"}},
		{"race", []string{"-race", "-short"}, []string{"-race"}},
		{"test selection is dropped", []string{"-run", "^TestUnit", "-v", "-count=1"}, nil},
		{"compile-only flags are dropped", []string{"-gcflags=-N", "-ldflags", "-s", "-cover", "-x"}, nil},
		{"module flags are kept", []string{"-mod=vendor", "-modfile", "alt.mod"}, []string{"-mod=vendor", "-modfile", "alt.mod"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Discovery(tt.testArgs)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Discovery(%v) = %v, want %v", tt.testArgs, got, tt.want)
			}
		})
	}
}

func TestParseFlagName(t *testing.T) {
	tests := []struct {
		name     string
		arg      string
		wantName string
		wantHas  bool
	}{
		{"single dash bool", "-race", "race", false},
		{"double dash bool", "--race", "race", false},
		{"single dash with value", "-tags=integration", "tags", true},
		{"double dash with value", "--tags=integration", "tags", true},
		{"not a flag", "^TestUnit", "", false},
		{"bare dash", "-", "", false},
		{"triple dash", "---race", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			name, hasValue := parseFlagName(tt.arg)
			if name != tt.wantName || hasValue != tt.wantHas {
				t.Errorf("parseFlagName(%q) = (%q, %v), want (%q, %v)", tt.arg, name, hasValue, tt.wantName, tt.wantHas)
			}
		})
	}
}

func TestTestRun_FlagsSuffice(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		want   []string
		wantOK bool
	}{
		{name: "none", args: nil, want: nil, wantOK: true},
		{name: "bool and value flags", args: []string{"-short", "-run", "^TestA$", "-count=1"}, want: []string{"-test.short", "-test.run=^TestA$", "-test.count=1"}, wantOK: true},
		{name: "double dash", args: []string{"--run=X"}, want: []string{"-test.run=X"}, wantOK: true},
		{name: "build flags are dropped", args: []string{"-tags=unit", "-race", "-gcflags", "-N", "-v"}, want: []string{"-test.v"}, wantOK: true},
		{name: "already test form", args: []string{"-test.run=X", "-test.short"}, want: []string{"-test.run=X", "-test.short"}, wantOK: true},
		{name: "user timeout", args: []string{"-timeout", "5s"}, want: []string{"-test.timeout=5s"}, wantOK: true},
		{name: "exec cannot be translated", args: []string{"-exec", "x"}, wantOK: false},
		{name: "json cannot be translated", args: []string{"-json"}, wantOK: false},
		{name: "positional argument", args: []string{"./..."}, wantOK: false},
		{name: "missing value", args: []string{"-run"}, wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := Split(tt.args)
			if ok := run.FlagsSuffice(); ok != tt.wantOK {
				t.Fatalf("Split(%v).FlagsSuffice() = %v, want %v", tt.args, ok, tt.wantOK)
			}

			if tt.wantOK && !reflect.DeepEqual(run.Flags, tt.want) {
				t.Errorf("Split(%v).Flags = %v, want %v", tt.args, run.Flags, tt.want)
			}
		})
	}
}

func TestSplit(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want TestRun
	}{
		{name: "-exec with its value apart", args: []string{"-exec", "env A=1", "-short"}, want: TestRun{Flags: []string{"-test.short"}, Exec: []string{"env", "A=1"}}},
		{name: "-exec with a quoted field", args: []string{`-exec=sh "a b"  'c d'`}, want: TestRun{Exec: []string{"sh", "a b", "c d"}}},
		{name: "-json", args: []string{"-json"}, want: TestRun{JSON: true}},
		{name: "-json off", args: []string{"-json=false"}, want: TestRun{}},
		{name: "-vet", args: []string{"-vet", "all"}, want: TestRun{Vet: "all"}},
		{
			name: "flags of the tests stay in their order, after the others",
			args: []string{"-strict", "-mode", "fast", "-run", "X", "-level=2"},
			want: TestRun{Flags: []string{"-test.run=X"}, Own: []string{"-strict", "-mode", "fast", "-level=2"}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Split(tt.args); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Split(%q) = %#v, want %#v", tt.args, got, tt.want)
			}
		})
	}
}

func TestRunFlags(t *testing.T) {
	got := RunFlags(" -short -tags=a '-run=^Test A$' -race -vet=off -exec=env -json -trimpath -test.v ")
	want := []string{"-short", "-run=^Test A$", "-exec=env", "-json", "-test.v"}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("RunFlags = %q, want %q", got, want)
	}
}

func TestHasTestFlag(t *testing.T) {
	if !HasTestFlag([]string{"-timeout=5s"}, "timeout") || !HasTestFlag([]string{"-test.timeout", "5s"}, "timeout") {
		t.Error("HasTestFlag must see -timeout in both forms")
	}

	if HasTestFlag([]string{"-short"}, "timeout") {
		t.Error("HasTestFlag must not report an absent flag")
	}
}
