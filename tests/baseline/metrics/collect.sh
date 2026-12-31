#!/usr/bin/env bash
# Collects the v3 baseline metrics: environment, dependency counts, test
# counts, binary, bundle and image sizes, cold build times, Go benchmarks and a
# short resource-limited runtime run. Later changes are measured against the
# files this writes.
#
#   collect.sh --out DIR [--only SECTION[,SECTION...]]
#   collect.sh --check DIR [--allow-deferred]
#
# Sections, in order: env deps tests sizes build bench runtime.
# --check fails unless every metric file exists and is non-empty. With
# --allow-deferred a missing file passes when DIR holds FILE.deferred, a note
# saying why that metric could not be collected on this host; the notes are
# listed so they are not forgotten.
#
# Settings (environment):
#   RUNS=3              cold build repetitions (median recorded)
#   BENCH_COUNT=5       go test -count for benchmarks
#   WARMUP_S=600        runtime warm-up seconds
#   MEASURE_S=600       runtime measuring seconds
#   STATS_EVERY_S=5     docker stats interval
#   LINES_PER_S=50      synthetic lines appended per agent per second
#   LATENCY_CALLS=200   sequential requests per endpoint
#   CPU_LIMIT=0.5 MEM_LIMIT=512m   per container, as in the Helm chart
#   AGENT_IMAGE, DASHBOARD_IMAGE   images for the runtime run; default: the
#                       images the build section made from this checkout
#   PLATFORM=linux/amd64           image platform for builds
#
# Needs bash 4.3+, git, go, node and pnpm (the versions the repository pins),
# python3, curl, jq, awk and GNU coreutils (Linux). Docker is needed for image
# builds and the runtime run; the host must reach container addresses
# directly (Linux Docker, not Docker Desktop). Everything Docker creates
# carries the label tld-v4-test. Containers and the network are removed at
# the end; the built images tld-v4-test/*:baseline are kept for --only runtime.
# The runtime network is internal, so the containers cannot reach the
# internet. The script deletes and reinstalls dashboard/node_modules.
set -euo pipefail
if ((BASH_VERSINFO[0] < 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] < 3))); then
	echo "${0##*/}: needs bash 4.3 or later (this is $BASH_VERSION)." >&2
	exit 2
fi

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
root="$(cd "$here/../../.." && pwd)"
label=tld-v4-test

RUNS="${RUNS:-3}"
BENCH_COUNT="${BENCH_COUNT:-5}"
WARMUP_S="${WARMUP_S:-600}"
MEASURE_S="${MEASURE_S:-600}"
STATS_EVERY_S="${STATS_EVERY_S:-5}"
LINES_PER_S="${LINES_PER_S:-50}"
LATENCY_CALLS="${LATENCY_CALLS:-200}"
CPU_LIMIT="${CPU_LIMIT:-0.5}"
MEM_LIMIT="${MEM_LIMIT:-512m}"
PLATFORM="${PLATFORM:-linux/amd64}"

# Every file a complete collection holds. --check reads this list.
METRIC_FILES=(
	env.txt
	deps.tsv
	tests.tsv
	tests-go-agent.json tests-go-cli.json tests-dashboard.json
	size-binaries.tsv
	size-dist.tsv
	size-images.tsv
	build-pnpm-install.tsv
	build-docker.tsv
	bench-agent.txt bench-cli.txt
	runtime-env.txt
	runtime-stats.tsv
	runtime-stats-summary.tsv
	runtime-latency.tsv
	runtime-latency-raw.tsv
)
SECTIONS=(env deps tests sizes build bench runtime)
RUNTIME_FILES=(runtime-env.txt runtime-stats.tsv runtime-stats-summary.tsv runtime-latency.tsv runtime-latency-raw.tsv)

usage() {
	sed -n '2,36p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
	exit 2
}

log() { printf '[%s] %s\n' "$(date -u +%H:%M:%S)" "$*" >&2; }

# defer FILE REASON: record that FILE could not be collected here.
defer() {
	local file="$1"
	shift
	printf '%s\n' "$*" >"$out/$file.deferred"
	log "deferred $file: $*"
}

median() { sort -n | awk '{a[NR]=$1} END {if (NR==0) exit 1; if (NR%2) print a[(NR+1)/2]; else printf "%.3f\n", (a[NR/2]+a[NR/2+1])/2}'; }

# Seconds since the epoch with millisecond precision, and arithmetic on them.
now() { date +%s.%3N; }
sub() { awk -v a="$1" -v b="$2" 'BEGIN {printf "%.3f\n", a - b}'; }
before() { awk -v a="$1" -v b="$2" 'BEGIN {exit !(a < b)}'; }

check() {
	local dir="$1" allow="$2" bad=0 deferred=0 f
	if [ ! -d "$dir" ]; then
		echo "check: $dir is not a directory" >&2
		return 1
	fi
	for f in "${METRIC_FILES[@]}"; do
		# A table needs a data row below its header.
		if [ -s "$dir/$f" ] && { [[ $f != *.tsv ]] || [ "$(wc -l <"$dir/$f")" -ge 2 ]; }; then
			continue
		fi
		if [ "$allow" = 1 ] && [ -s "$dir/$f.deferred" ]; then
			printf 'DEFERRED %s: %s\n' "$f" "$(head -n 1 "$dir/$f.deferred")"
			deferred=$((deferred + 1))
			continue
		fi
		printf 'MISSING %s\n' "$f"
		bad=$((bad + 1))
	done
	printf 'check: %d files, %d missing, %d deferred\n' "${#METRIC_FILES[@]}" "$bad" "$deferred"
	[ "$bad" -eq 0 ]
}

docker_ok() { command -v docker >/dev/null && docker info >/dev/null 2>&1; }

pnpm_install() { (cd "$root/dashboard" && pnpm install --frozen-lockfile --reporter=silent >/dev/null); }

# --- sections ---------------------------------------------------------------

section_env() {
	log "env"
	{
		echo "collected_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		echo "commit=$(git -C "$root" rev-parse HEAD)"
		echo "branch=$(git -C "$root" rev-parse --abbrev-ref HEAD)"
		echo "dirty_files=$(git -C "$root" status --porcelain --untracked-files=no | wc -l | tr -d ' ')"
		echo "go=$(go version)"
		echo "node=$(node --version)"
		echo "pnpm=$(pnpm --version)"
		echo "kernel=$(uname -srm)"
		echo "cpu_model=$(awk -F': ' '/^model name/ {print $2; exit}' /proc/cpuinfo)"
		echo "cpu_count=$(nproc)"
		echo "mem_total_kib=$(awk '/^MemTotal/ {print $2}' /proc/meminfo)"
		echo "worktree_fs=$(df -PT "$root" | awk 'NR==2 {print $2}')"
		echo "load_avg=$(cut -d' ' -f1-3 /proc/loadavg)"
		echo "open_files_limit=$(ulimit -n)"
		if docker_ok; then
			echo "docker_server=$(docker version --format '{{.Server.Version}}')"
			echo "docker_cpus=$(docker info --format '{{.NCPU}}')"
			echo "docker_mem_bytes=$(docker info --format '{{.MemTotal}}')"
			echo "docker_storage=$(docker info --format '{{.Driver}}')"
			echo "docker_cgroup=$(docker info --format '{{.CgroupDriver}} v{{.CgroupVersion}}')"
		else
			echo "docker=unavailable"
		fi
	} >"$out/env.txt"
}

section_deps() {
	log "deps"
	local m all direct kind
	printf 'project\tkind\tcount\n' >"$out/deps.tsv"
	for m in agent cli; do
		all="$(cd "$root/$m" && go list -m all | tail -n +2 | wc -l | tr -d ' ')"
		direct="$(cd "$root/$m" && go list -m -f '{{if not .Indirect}}{{if not .Main}}{{.Path}}{{end}}{{end}}' all | grep -c . || true)"
		# modules_all leaves out the main module; go list -m all | wc -l is one more.
		printf 'go:%s\tmodules_all\t%s\ngo:%s\tmodules_direct\t%s\n' "$m" "$all" "$m" "$direct" >>"$out/deps.tsv"
	done
	pnpm_install
	for kind in prod dev; do
		(cd "$root/dashboard" && pnpm list --depth Infinity --json "--$kind") >"$out/deps-pnpm-$kind.json"
		python3 - "$out/deps-pnpm-$kind.json" "$kind" >>"$out/deps.tsv" <<'PY'
import json, sys
data = json.load(open(sys.argv[1]))
seen = set()
def walk(deps):
    for name, info in (deps or {}).items():
        key = (name, info.get("version"))
        if key in seen:
            continue
        seen.add(key)
        walk(info.get("dependencies"))
for project in data:
    for field in ("dependencies", "devDependencies", "optionalDependencies"):
        walk(project.get(field))
print(f"pnpm:dashboard\t{sys.argv[2]}_packages_unique\t{len(seen)}")
print(f"pnpm:dashboard\t{sys.argv[2]}_names_unique\t{len({n for n, _ in seen})}")
PY
	done
}

# go_counts FILE: passed failed skipped for the test events in go test -json output.
go_counts() {
	python3 - "$1" <<'PY'
import json, sys
c = {"pass": 0, "fail": 0, "skip": 0}
for line in open(sys.argv[1]):
    try:
        e = json.loads(line)
    except ValueError:
        continue
    if e.get("Test") and e.get("Action") in c:
        c[e["Action"]] += 1
print(c["pass"], c["fail"], c["skip"])
PY
}

section_tests() {
	log "tests"
	local m rc counts
	printf 'suite\tpassed\tfailed\tskipped\texit\n' >"$out/tests.tsv"
	for m in agent cli; do
		rc=0
		(cd "$root/$m" && go test -json -count=1 ./...) >"$out/tests-go-$m.json" 2>"$out/tests-go-$m.stderr" || rc=$?
		read -r -a counts < <(go_counts "$out/tests-go-$m.json")
		printf 'go:%s\t%s\t%s\t%s\t%s\n' "$m" "${counts[0]}" "${counts[1]}" "${counts[2]}" "$rc" >>"$out/tests.tsv"
	done
	pnpm_install
	rc=0
	rm -f "$out/tests-dashboard.json"
	(cd "$root/dashboard" && pnpm exec vitest run --reporter=json --outputFile="$out/tests-dashboard.json") \
		>"$out/tests-dashboard.log" 2>&1 || rc=$?
	if [ -s "$out/tests-dashboard.json" ]; then
		jq -r --arg rc "$rc" '"vitest:dashboard\t\(.numPassedTests)\t\(.numFailedTests)\t\(.numPendingTests + .numTodoTests)\t\($rc)"' \
			"$out/tests-dashboard.json" >>"$out/tests.tsv"
	else
		printf 'vitest:dashboard\t-\t-\t-\t%s\n' "$rc" >>"$out/tests.tsv"
	fi
}

# compressed_sizes FILE...: path, raw, gzip -9 and brotli quality 11 sizes
# (through node, so no extra compressor is needed).
compressed_sizes() {
	node -e '
const fs = require("fs"), zlib = require("zlib");
for (const f of process.argv.slice(1)) {
  const b = fs.readFileSync(f);
  const gz = zlib.gzipSync(b, { level: 9 }).length;
  const br = zlib.brotliCompressSync(b, { params: { [zlib.constants.BROTLI_PARAM_QUALITY]: 11 } }).length;
  console.log([f, b.length, gz, br].join("\t"));
}' "$@"
}

section_sizes() {
	log "sizes"
	local bin="$out/bin" t os arch name files
	mkdir -p "$bin"
	printf 'binary\tgoos\tgoarch\tbytes\n' >"$out/size-binaries.tsv"
	(cd "$root/agent" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$bin/agent-linux-amd64" ./cmd/agent)
	printf 'agent\tlinux\tamd64\t%s\n' "$(stat -c %s "$bin/agent-linux-amd64")" >>"$out/size-binaries.tsv"
	# The five targets of cli/Makefile build-all.
	for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
		os="${t%/*}" arch="${t#*/}" name="cli-${t/\//-}"
		[ "$os" = windows ] && name="$name.exe"
		(cd "$root/cli" && CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "$bin/$name" ./cmd/traefik-log-dashboard)
		printf 'cli\t%s\t%s\t%s\n' "$os" "$arch" "$(stat -c %s "$bin/$name")" >>"$out/size-binaries.tsv"
	done
	rm -rf "$bin"

	pnpm_install
	(cd "$root/dashboard" && pnpm run build >"$out/size-dist-build.log" 2>&1)
	mapfile -t files < <(cd "$root/dashboard" && find dist dist-server -type f | LC_ALL=C sort)
	{
		printf 'file\tbytes\tgzip9\tbrotli11\n'
		(cd "$root/dashboard" && compressed_sizes "${files[@]}")
	} >"$out/size-dist.tsv"
	awk -F'\t' 'NR>1 {split($1,p,"/"); r[p[1]]+=$2; g[p[1]]+=$3; b[p[1]]+=$4}
		END {for (k in r) printf "%s/ (total)\t%d\t%d\t%d\n", k, r[k], g[k], b[k]}' "$out/size-dist.tsv" |
		LC_ALL=C sort >>"$out/size-dist.tsv"
	# The build rewrites the tracked output under dist-server/; put it back.
	git -C "$root" checkout -- dashboard/dist-server 2>/dev/null || true

	if docker_ok && { [ -n "${AGENT_IMAGE:-}" ] || [ -n "${DASHBOARD_IMAGE:-}" ] || [ -s "$out/.images" ]; }; then
		images_size
	elif [ ! -s "$out/size-images.tsv" ]; then
		defer size-images.tsv "no images measured yet: the build section makes them, or set AGENT_IMAGE and DASHBOARD_IMAGE"
	fi
}

images_size() {
	local name ref
	printf 'image\tref\tplatform\tid\tbytes\n' >"$out/size-images.tsv"
	for name in agent dashboard; do
		ref="$(image_ref "$name")" || continue
		docker image inspect "$ref" >/dev/null 2>&1 || docker pull -q --platform "$PLATFORM" "$ref" >/dev/null
		docker image inspect --format "$name	$ref	{{.Os}}/{{.Architecture}}	{{.Id}}	{{.Size}}" "$ref" >>"$out/size-images.tsv"
	done
	rm -f "$out/size-images.tsv.deferred"
}

# image_ref agent|dashboard: the image to measure and run.
image_ref() {
	local v
	if [ "$1" = agent ]; then v="${AGENT_IMAGE:-}"; else v="${DASHBOARD_IMAGE:-}"; fi
	if [ -z "$v" ] && [ -s "$out/.images" ]; then
		v="$(awk -v n="$1" '$1==n {print $2}' "$out/.images")"
	fi
	[ -n "$v" ] && printf '%s\n' "$v"
}

section_build() {
	log "build"
	local i t0 t1 store times=()
	# Cold pnpm install: empty store, empty cache, no node_modules.
	printf 'run\tseconds\n' >"$out/build-pnpm-install.tsv.tmp"
	for ((i = 1; i <= RUNS; i++)); do
		store="$(mktemp -d)"
		rm -rf "$root/dashboard/node_modules"
		t0="$(now)"
		(cd "$root/dashboard" && pnpm install --frozen-lockfile --reporter=silent \
			--store-dir "$store/store" --config.cache-dir="$store/cache" >/dev/null)
		t1="$(now)"
		times+=("$(sub "$t1" "$t0")")
		printf '%s\t%s\n' "$i" "${times[-1]}" >>"$out/build-pnpm-install.tsv.tmp"
		rm -rf "$store" "$root/dashboard/node_modules"
	done
	printf 'median\t%s\n' "$(printf '%s\n' "${times[@]}" | median)" >>"$out/build-pnpm-install.tsv.tmp"
	mv "$out/build-pnpm-install.tsv.tmp" "$out/build-pnpm-install.tsv"
	# Leave a normal install behind for the other sections.
	pnpm_install

	if ! docker_ok; then
		defer build-docker.tsv "no Docker engine on this host; run the build section where Docker can build the images"
		return 0
	fi
	local name tag ok=1 dt=()
	printf 'image\trun\tseconds\n' >"$out/build-docker.tsv.tmp"
	: >"$out/.images"
	for name in agent dashboard; do
		tag="$label/$name:baseline"
		dt=()
		for ((i = 1; i <= RUNS; i++)); do
			t0="$(now)"
			if ! docker build --no-cache --platform "$PLATFORM" --label "$label" -t "$tag" "$root/$name" \
				>"$out/build-docker-$name-$i.log" 2>&1; then
				ok=0
				break
			fi
			t1="$(now)"
			dt+=("$(sub "$t1" "$t0")")
			printf '%s\t%s\t%s\n' "$name" "$i" "${dt[-1]}" >>"$out/build-docker.tsv.tmp"
		done
		[ "$ok" = 1 ] || break
		printf '%s\tmedian\t%s\n' "$name" "$(printf '%s\n' "${dt[@]}" | median)" >>"$out/build-docker.tsv.tmp"
		printf '%s %s\n' "$name" "$tag" >>"$out/.images"
	done
	if [ "$ok" = 1 ]; then
		mv "$out/build-docker.tsv.tmp" "$out/build-docker.tsv"
		rm -f "$out/build-docker.tsv.deferred"
		images_size
	else
		rm -f "$out/build-docker.tsv.tmp" "$out/.images"
		defer build-docker.tsv "docker build of $name failed on this host (log build-docker-$name-$i.log): $(grep -m1 -iE 'error|failed' "$out/build-docker-$name-$i.log" | cut -c1-200)"
	fi
}

section_bench() {
	log "bench"
	local m
	for m in agent cli; do
		# A failing benchmark is recorded, and the other sections still run.
		(cd "$root/$m" && go test -run='^$' -bench=. -benchmem -count="$BENCH_COUNT" ./...) >"$out/bench-$m.txt" 2>&1 ||
			echo "# go test exit $?" >>"$out/bench-$m.txt"
		# A module without benchmarks still gets a non-empty file saying so.
		grep -q '^Benchmark' "$out/bench-$m.txt" || echo "# no benchmarks in $m" >>"$out/bench-$m.txt"
	done
}

cleanup_runtime() {
	if [ -n "${appender_pid:-}" ]; then kill "$appender_pid" 2>/dev/null || true; fi
	if [ -n "${stats_pid:-}" ]; then kill "$stats_pid" 2>/dev/null || true; fi
	docker ps -aq --filter "label=tld-v4-test.run=$run_id" | xargs -r docker rm -f >/dev/null 2>&1 || true
	docker network rm "$net" >/dev/null 2>&1 || true
	if [ -n "${logs:-}" ]; then rm -rf "$logs"; fi
}

# latency NAME URL [curl args...]: LATENCY_CALLS sequential requests.
latency() {
	local name="$1" url="$2" i t code
	shift 2
	for ((i = 1; i <= LATENCY_CALLS; i++)); do
		# A failed request prints code 000; the summary counts it as an error,
		# not as a sample.
		read -r code t < <(curl -s -o /dev/null -w '%{http_code} %{time_total}\n' --max-time 30 "$@" "$url" || true)
		printf '%s\t%s\t%s\t%s\n' "$name" "$i" "$code" "$t" >>"$out/runtime-latency-raw.tsv"
	done
}

section_runtime() {
	log "runtime"
	local f agent_img="" dash_img=""
	if docker_ok; then
		agent_img="$(image_ref agent)" || true
		dash_img="$(image_ref dashboard)" || true
	fi
	if [ -z "$agent_img" ] || [ -z "$dash_img" ]; then
		for f in "${RUNTIME_FILES[@]}"; do
			defer "$f" "no Docker engine or no images to run (the build section made none and AGENT_IMAGE/DASHBOARD_IMAGE are not set)"
		done
		return 0
	fi

	# Record the size of the images this run uses when no build measured them.
	[ -s "$out/size-images.tsv" ] || images_size

	run_id="$(date +%s)" net="$label-net-$run_id" logs="$(mktemp -d)"
	trap cleanup_runtime EXIT
	trap 'exit 130' INT TERM
	local token=baseline-runtime-token a i ip_a1 ip_d start end t
	local names=("$label-agent1-$run_id" "$label-agent2-$run_id" "$label-dashboard-$run_id")
	docker network create --internal --label "$label" "$net" >/dev/null
	local common=(--label "$label" --label "tld-v4-test.run=$run_id" --network "$net" --cpus "$CPU_LIMIT" --memory "$MEM_LIMIT")
	for a in 1 2; do
		mkdir -p "$logs/a$a"
		: >"$logs/a$a/access.log"
		: >"$logs/a$a/traefik.log"
		docker run -d --name "$label-agent$a-$run_id" "${common[@]}" \
			-v "$logs/a$a:/logs:ro" \
			-e TRAEFIK_LOG_DASHBOARD_ACCESS_PATH=/logs/access.log \
			-e TRAEFIK_LOG_DASHBOARD_ERROR_PATH=/logs/traefik.log \
			-e TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN="$token" \
			-e TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING=true \
			-e TRAEFIK_LOG_DASHBOARD_LOG_FORMAT=json \
			-e PORT=5000 "$agent_img" >/dev/null
	done
	docker run -d --name "$label-dashboard-$run_id" "${common[@]}" \
		-e AGENT_1_ID=agent-env-baseline-a1 -e AGENT_1_NAME="Baseline 1" -e AGENT_1_URL="http://$label-agent1-$run_id:5000" -e AGENT_1_TOKEN="$token" \
		-e AGENT_2_ID=agent-env-baseline-a2 -e AGENT_2_NAME="Baseline 2" -e AGENT_2_URL="http://$label-agent2-$run_id:5000" -e AGENT_2_TOKEN="$token" \
		-e DASHBOARD_AGENTS_ENV_ONLY=true -e PORT=3000 "$dash_img" >/dev/null

	python3 "$here/append-logs.py" --rate "$LINES_PER_S" "$logs/a1/access.log" "$logs/a2/access.log" &
	appender_pid=$!

	ip_a1="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$label-agent1-$run_id")"
	ip_d="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$label-dashboard-$run_id")"
	for ((i = 0; i < 60; i++)); do
		curl -sf -o /dev/null -H "Authorization: Bearer $token" "http://$ip_a1:5000/api/logs/status" &&
			curl -sf -o /dev/null "http://$ip_d:3000/" && break
		sleep 1
	done
	if [ "$i" -ge 60 ]; then
		log "runtime: the agent or the dashboard did not answer within 60 s"
		return 1
	fi

	{
		echo "run_id=$run_id"
		echo "agent_image=$agent_img $(docker image inspect -f '{{.Id}}' "$agent_img")"
		echo "dashboard_image=$dash_img $(docker image inspect -f '{{.Id}}' "$dash_img")"
		echo "agent_digests=$(docker image inspect -f '{{join .RepoDigests " "}}' "$agent_img")"
		echo "dashboard_digests=$(docker image inspect -f '{{join .RepoDigests " "}}' "$dash_img")"
		echo "limits=cpus $CPU_LIMIT memory $MEM_LIMIT per container"
		echo "shape=2 agents, 1 dashboard, $LINES_PER_S lines/s appended per agent"
		echo "warmup_s=$WARMUP_S measure_s=$MEASURE_S stats_every_s=$STATS_EVERY_S latency_calls=$LATENCY_CALLS"
		echo "network=internal (no internet)"
		echo "host_load_at_start=$(cut -d' ' -f1-3 /proc/loadavg)"
	} >"$out/runtime-env.txt"

	log "runtime warm-up ${WARMUP_S}s"
	sleep "$WARMUP_S"

	log "runtime measure ${MEASURE_S}s"
	printf 'elapsed_s\tcontainer\tcpu_pct\tmem_used\tmem_limit\n' >"$out/runtime-stats.tsv.tmp"
	start="$(now)"
	end="$(awk -v a="$start" -v b="$MEASURE_S" 'BEGIN {printf "%.3f\n", a + b}')"
	(
		while before "$(now)" "$end"; do
			t="$(sub "$(now)" "$start")"
			# Sleep alongside the sample so samples are STATS_EVERY_S apart.
			sleep "$STATS_EVERY_S" &
			docker stats --no-stream --format '{{.Name}}	{{.CPUPerc}}	{{.MemUsage}}' "${names[@]}" |
				awk -F'\t' -v t="$t" '{split($3,m," / "); sub(/%/,"",$2); printf "%s\t%s\t%s\t%s\t%s\n", t, $1, $2, m[1], m[2]}'
			wait
		done
	) >>"$out/runtime-stats.tsv.tmp" &
	stats_pid=$!

	# Latency is sampled at the start of the measuring window, while the
	# stats loop keeps running to its end. The access request uses the
	# agent's default line count, as a plain request does.
	printf 'endpoint\tcall\thttp_code\tseconds\n' >"$out/runtime-latency-raw.tsv"
	latency dashboard-proxy-logs-access "http://$ip_d:3000/api/logs/access" -H "X-Agent-Id: agent-env-baseline-a1"
	latency agent-logs-status "http://$ip_a1:5000/api/logs/status" -H "Authorization: Bearer $token"

	wait "$stats_pid"
	stats_pid=""
	mv "$out/runtime-stats.tsv.tmp" "$out/runtime-stats.tsv"
	echo "host_load_at_end=$(cut -d' ' -f1-3 /proc/loadavg)" >>"$out/runtime-env.txt"
	echo "appended_lines=$(wc -l <"$logs/a1/access.log") $(wc -l <"$logs/a2/access.log")" >>"$out/runtime-env.txt"

	python3 - "$out/runtime-latency-raw.tsv" >"$out/runtime-latency.tsv" <<'PY'
import csv, sys
rows, codes, errors = {}, {}, 0
for r in csv.DictReader(open(sys.argv[1]), delimiter="\t"):
    v = rows.setdefault(r["endpoint"], [])
    c = codes.setdefault(r["endpoint"], {})
    c[r["http_code"]] = c.get(r["http_code"], 0) + 1
    if r["http_code"].startswith("2"):
        v.append(float(r["seconds"]) * 1000)
    else:
        errors += 1
def pct(v, p):
    v = sorted(v)
    k = (len(v) - 1) * p / 100
    f = int(k)
    c = min(f + 1, len(v) - 1)
    return v[f] + (v[c] - v[f]) * (k - f)
print("endpoint\tok_calls\tp50_ms\tp95_ms\tp99_ms\tmax_ms\thttp_codes")
for name, v in rows.items():
    cs = ",".join(f"{k}:{n}" for k, n in sorted(codes[name].items()))
    if v:
        print(f"{name}\t{len(v)}\t{pct(v,50):.2f}\t{pct(v,95):.2f}\t{pct(v,99):.2f}\t{max(v):.2f}\t{cs}")
    else:
        print(f"{name}\t0\t-\t-\t-\t-\t{cs}")
# Only answered (2xx) requests are samples; any other answer fails the run.
sys.exit(1 if errors else 0)
PY
	python3 - "$out/runtime-stats.tsv" >"$out/runtime-stats-summary.tsv" <<'PY'
import csv, re, sys
units = {"B": 1, "KiB": 1024, "MiB": 1024**2, "GiB": 1024**3, "kB": 1000, "MB": 1000**2, "GB": 1000**3}
def mib(s):
    m = re.match(r"([\d.]+)\s*([A-Za-z]+)", s.strip())
    return float(m.group(1)) * units.get(m.group(2), 1) / 1024**2 if m else float("nan")
data = {}
for r in csv.DictReader(open(sys.argv[1]), delimiter="\t"):
    name = re.sub(r"-\d+$", "", r["container"])
    d = data.setdefault(name, {"cpu": [], "mem": []})
    try:
        cpu = float(r["cpu_pct"])
    except ValueError:  # "--" for a container that has stopped
        continue
    d["cpu"].append(cpu)
    d["mem"].append(mib(r["mem_used"]))
print("container\tsamples\tcpu_mean_pct\tcpu_max_pct\tmem_mean_mib\tmem_max_mib")
for name, d in sorted(data.items()):
    n = len(d["cpu"])
    if not n:
        continue
    print(f"{name}\t{n}\t{sum(d['cpu'])/n:.2f}\t{max(d['cpu']):.2f}\t{sum(d['mem'])/n:.1f}\t{max(d['mem']):.1f}")
PY
	for f in "${RUNTIME_FILES[@]}"; do rm -f "$out/$f.deferred"; done
	cleanup_runtime
	trap - EXIT
}

# --- main -------------------------------------------------------------------

mode="" dir="" allow=0 only=""
while [ $# -gt 0 ]; do
	case "$1" in
	--out) mode=collect dir="${2:?}"; shift 2 ;;
	--check) mode=check dir="${2:?}"; shift 2 ;;
	--allow-deferred) allow=1; shift ;;
	--only) only="${2:?}"; shift 2 ;;
	-h | --help) usage ;;
	*) echo "unknown argument: $1" >&2; usage ;;
	esac
done
[ -n "$mode" ] || usage

if [ "$mode" = check ]; then
	check "$dir" "$allow"
	exit
fi

mkdir -p "$dir"
out="$(cd "$dir" && pwd)"
# The build section rewrites the tracked dashboard/dist-server and puts it back
# with git checkout, so it must hold no local edits.
if [ -n "$(git -C "$root" status --porcelain -- dashboard/dist-server)" ]; then
	echo "dashboard/dist-server has local changes; commit or stash them first" >&2
	exit 2
fi
for tool in git go node pnpm python3 curl jq awk; do
	command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 2; }
done
for s in "${SECTIONS[@]}"; do
	if [ -n "$only" ] && [[ ",$only," != *",$s,"* ]]; then
		continue
	fi
	"section_$s"
done
log "done; run: $0 --check $out"
