#!/usr/bin/env bash
# Measures gomu, and optionally an older gomu or gomagi, on fixed modules.
#
# Usage:
#   bench/bench.sh light          gomu HEAD vs BASE_REF on 4 files of pflag
#   bench/bench.sh full [NAME...] every tool in TOOLS over whole modules
#
# Environment:
#   WORKDIR   where clones, tools and results go (default: $TMPDIR/gomu-bench)
#   TOOLS     tools of a full run (default: "gomu gomagi"); "gomu-base" adds BASE_REF
#   BASE_REF  git ref of the older gomu (default: origin/main)
#   WORKERS   workers per tool (default: 2)
#   LIMIT     seconds per run (default: 3600)
#   GOMAGI_VERSION  (default: v0.9.0)
#
# Each run gets a fresh GOCACHE warmed with the unmutated tests: a shared
# cache lets a later run reuse the compiled and passed mutants of an earlier
# one, which once made a run look 2.5 times as fast as it was. Runs go one at
# a time under nice, so the machine stays usable.
set -uo pipefail

mode=${1:?usage: bench.sh light|full [NAME...]}
shift
root=$(cd "$(dirname "$0")/.." && pwd)
work=${WORKDIR:-${TMPDIR:-/tmp}/gomu-bench}
workers=${WORKERS:-2}
limit=${LIMIT:-3600}
base_ref=${BASE_REF:-origin/main}
gomagi_version=${GOMAGI_VERSION:-v0.9.0}
mkdir -p "$work/tools" "$work/src" "$work/runs" "$work/cache"
# A released toolchain: go/packages in gomagi cannot read the export data of
# a development build.
export GOTOOLCHAIN=${GOTOOLCHAIN:-go1.26.11}

now() { python3 -c 'import time; print(time.time())'; }

build_gomu() { # name ref
	local out=$work/tools/$1
	if [ "$2" = HEAD ]; then
		(cd "$root" && go build -o "$out" ./cmd/gomu)
	else
		local src=$work/tools/$1-src
		rm -rf "$src" && mkdir -p "$src"
		git -C "$root" archive "$2" | tar -x -C "$src"
		(cd "$src" && go build -o "$out" ./cmd/gomu)
	fi
}

clone() { # name url commit
	local dir=$work/src/$1
	[ -d "$dir/.git" ] || git clone -q "$2" "$dir"
	git -C "$dir" checkout -q --force "$3"
	git -C "$dir" clean -qfdx
}

command_of() { # tool out
	case $1 in
	gomu | gomu-base) echo "$work/tools/$1 run --incremental=false --workers $workers --output json --fail-on-gate=false ." ;;
	gomagi) echo "$work/tools/gomagi run --workers $workers --output $2/report.json ./..." ;;
	esac
}

run() { # target tool dir
	local name=$1 tool=$2 dir=$3 out=$work/runs/$1-$2
	rm -rf "$out" && mkdir -p "$out"
	export GOCACHE=$work/cache/$name-$tool
	rm -rf "$GOCACHE"
	(cd "$dir" && go test -count=1 ./... >/dev/null 2>&1)
	echo "== $(date +%T) $name $tool" >&2
	local start end
	start=$(now)
	# shellcheck disable=SC2046 # the command is split on purpose
	(cd "$dir" && timeout -k 30 "$limit" nice -n 19 /usr/bin/time -o "$out/time.txt" $(command_of "$tool" "$out") >"$out/log.txt" 2>&1)
	echo "exit=$?" >"$out/exit.txt"
	end=$(now)
	python3 -c "print(f'{$end - $start:.1f}')" >"$out/wall.txt"
	[ -f "$dir/mutation-report.json" ] && mv "$dir/mutation-report.json" "$out/report.json"
	echo "   $(cat "$out/wall.txt")s $(cat "$out/exit.txt")" >&2
	git -C "$dir" checkout -q --force HEAD
	git -C "$dir" clean -qfdx
}

case $mode in
light)
	build_gomu gomu HEAD
	build_gomu gomu-base "$base_ref"
	read -r _ url commit < <(grep '^pflag ' "$root/bench/targets.txt")
	clone pflag "$url" "$commit"
	dir=$work/src/pflag
	for tool in gomu-base gomu; do
		printf '*.go\n!string_slice.go\n!ip.go\n!count.go\n!duration_slice.go\n' >"$dir/.gomuignore"
		run pflag-light "$tool" "$dir"
	done
	;;
full)
	tools=${TOOLS:-gomu gomagi}
	for tool in $tools; do
		case $tool in
		gomu) build_gomu gomu HEAD ;;
		gomu-base) build_gomu gomu-base "$base_ref" ;;
		gomagi) GOBIN=$work/tools go install "github.com/nao1215/gomagi/cmd/gomagi@$gomagi_version" ;;
		esac
	done
	names=("$@")
	while read -r name url commit; do
		case $name in '#'* | '') continue ;; esac
		if [ ${#names[@]} -gt 0 ] && [[ ! " ${names[*]} " =~ " $name " ]]; then
			continue
		fi
		clone "$name" "$url" "$commit"
		for tool in $tools; do
			run "$name" "$tool" "$work/src/$name"
		done
	done <"$root/bench/targets.txt"
	;;
*)
	echo "unknown mode: $mode" >&2
	exit 2
	;;
esac

python3 "$root/bench/summarize.py" "$work/runs"
