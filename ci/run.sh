#!/usr/bin/env bash
# Runs all checks on this machine. Needs Go, and Docker for the Linux parts.
#
#   ci/run.sh          everything
#   ci/run.sh quick    without Docker, the race detector and fuzzing
#   ci/run.sh NAME...  only these steps, see below
set -uo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
adapters="adapters/thinkingcore adapters/workflow"

# in_adapters COMMAND... runs a command in the module of every adapter.
in_adapters() {
	local d
	for d in $adapters; do
		(cd "$d" && "$@") || return 1
	done
}

# binary ARCH builds the tests for Linux, to run without Go.
binary() {
	mkdir -p "$tmp/$1" && cp -r testdata "$tmp/$1/" && CGO_ENABLED=0 GOOS=linux GOARCH=$1 go test -c -o "$tmp/$1/gpy.test" .
}

step_lint() {
	local files
	files=$(gofmt -l .) || return 1
	[ -z "$files" ] || { echo "gofmt: $files"; return 1; }
	go vet ./... && in_adapters go vet ./... &&
		GOOS=linux GOARCH=amd64 go vet . && GOOS=windows GOARCH=amd64 go vet .
}
step_test() { go test ./...; }
step_adapter() { in_adapters go test ./...; }
step_race() { go test -race ./... && in_adapters go test -race .; }
step_fuzz() {
	local f
	for f in $(grep -ho '^func Fuzz[A-Za-z]*' ./*_test.go | cut -c6-); do
		go test -run xxx -fuzz "^$f\$" -fuzztime 10s . || return 1
	done
	go test -run xxx -fuzz '^FuzzFlow$' -fuzztime 10s ./flow
}
# In a container, on the processor of this machine.
step_linux() {
	local arch
	arch=$(docker version --format '{{.Server.Arch}}') && binary "$arch" &&
		docker run --rm --init -v "$tmp/$arch:/tests:ro" -w /tests alpine:3.22 ./gpy.test
}
# On a real amd64 kernel. Docker cannot do this on another processor: it
# translates the program, leaves out the system call filter, and workers do
# not start under their memory limits. Two machines share the tests, as an
# emulated processor needs its time.
step_amd64() {
	local first one two code=0
	first='^(TestPoolHostile|TestCancelLatency)$'
	binary amd64 && docker build -q -t gpy-amd64 ci/amd64 >/dev/null || return 1
	docker run --rm -v "$tmp/amd64:/tests:ro" gpy-amd64 -test.v -test.run "$first" >"$tmp/amd64.1" 2>&1 &
	one=$!
	docker run --rm -v "$tmp/amd64:/tests:ro" gpy-amd64 -test.v -test.skip "$first" >"$tmp/amd64.2" 2>&1 &
	two=$!
	wait $one || code=1
	wait $two || code=1
	cat "$tmp/amd64.1" "$tmp/amd64.2"
	return $code
}

step_rest() { step_race && step_fuzz; }

failed=()
# together runs steps at the same time and shows the output of failed ones.
together() {
	local s pids=() names=("$@") i
	for s in "$@"; do
		(
			start=$SECONDS
			"step_$s" >"$tmp/$s.log" 2>&1
			code=$?
			echo $((SECONDS - start)) >"$tmp/$s.time"
			exit $code
		) &
		pids+=($!)
	done
	for i in "${!pids[@]}"; do
		s=${names[$i]}
		if wait "${pids[$i]}"; then
			printf 'ok      %-8s %4ss\n' "$s" "$(cat "$tmp/$s.time")"
		else
			printf 'FAILED  %-8s %4ss\n' "$s" "$(cat "$tmp/$s.time" 2>/dev/null)"
			{ grep -E -A5 -- '--- FAIL|^panic|DATA RACE' "$tmp/$s.log" || cat "$tmp/$s.log"; } |
				grep -vE '^ *(=== |--- PASS)' | head -80 | sed 's/^/    /'
			failed+=("$s")
		fi
	done
}

case "${1:-all}" in
all)
	command -v docker >/dev/null && docker info >/dev/null 2>&1 || { echo "Docker is not running; ci/run.sh quick does without"; exit 2; }
	# In groups: tests of time limits fail on a machine that is overloaded.
	together lint adapter
	together test linux
	# The machines take minutes, but only the processors given to Docker.
	together amd64 rest
	;;
quick)
	together lint adapter
	together test
	;;
*)
	for s in "$@"; do
		declare -F "step_$s" >/dev/null || { echo "no step $s; there are:$(declare -F | grep -v step_rest | sed -n 's/.*step_/ /p' | tr -d '\n')"; exit 2; }
	done
	for s in "$@"; do together "$s"; done
	;;
esac
if [ ${#failed[@]} -gt 0 ]; then
	echo "failed: ${failed[*]}"
	exit 1
fi
echo "all checks passed in ${SECONDS}s"
