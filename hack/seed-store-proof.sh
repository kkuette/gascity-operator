#!/usr/bin/env bash
# Local proof of the seed's beads store, with the real gc, bd and dolt.
#
# The operator seeds a city with `gc init`. Seeded in ONE pass with the beads
# selector (--beads-target external --beads-transport direct), the store belongs
# to bd and gc cannot verify it: `gc doctor --check beads-store` reports
# "BdStore fallback" and every operation forks a bd process. Seeded in TWO
# passes (pass 1 with the selector into a work directory, which creates the
# database and its identity; pass 2 without the selector into the city, with
# --dolt-project-id read from the work directory), the city has a canonical
# endpoint and the same check reports "store accessible".
#
# This script plays both forms, and the replays of an interrupted seed, against
# a throwaway dolt sql-server on the loopback interface. It needs gc, bd, dolt,
# python3 and jq on the PATH, and nothing else: no cluster, no network, no
# supervisor (gc start is never run). The pods have little CPU and memory; the
# whole run is a few minutes of small commands, one process family at a time.
#
# Isolation (the script checks and prints it):
#   - one temporary root (mktemp -d) holds everything: HOME, GC_HOME, the
#     server's data, the cities, the work directories;
#   - every command runs under `env -i`, so no GC_*, BEADS_*, BD_* or DOLT_*
#     variable of the caller (for example the address of a real city's Dolt)
#     reaches gc, bd or dolt;
#   - the server listens on 127.0.0.1 on a free port, and is stopped by its pid
#     when the script ends (the root is removed with it, unless KEEP=1).
#
# Usage:
#   hack/seed-store-proof.sh            # exit 0 when every expectation holds
#   KEEP=1 hack/seed-store-proof.sh     # keep the temporary root (printed)
#
# Each case prints "== case ==", the observed values, and "ok: ..." for an
# expectation that holds; the first one that fails prints "FAIL: ..." and stops
# the script with a non-zero status. The output is the proof.
set -euo pipefail

for tool in gc bd dolt python3 jq; do
  command -v "$tool" >/dev/null 2>&1 || { echo "FAIL: $tool is not on the PATH" >&2; exit 2; }
done

ROOT=$(mktemp -d)
HOME_DIR="$ROOT/home"
GCHOME="$HOME_DIR/.gc"
SRC="$ROOT/src"
CITIES="$ROOT/cities"
SEEDTMP="$ROOT/seed-tmp"
CITY_NAME=example-city
SERVER_PID=""

mkdir -p "$HOME_DIR" "$ROOT/dolt" "$SRC" "$CITIES"

cleanup() {
  local rc=$?
  if [ -n "$SERVER_PID" ] && kill -0 "$SERVER_PID" 2>/dev/null; then
    kill "$SERVER_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$SERVER_PID" 2>/dev/null || break; sleep 1; done
    kill -9 "$SERVER_PID" 2>/dev/null || true
  fi
  if [ "${KEEP:-0}" = 1 ]; then
    echo "kept: $ROOT"
  else
    # a bd or dolt process that is still flushing its event queue can recreate a
    # file under HOME while rm runs: try again a few times.
    for _ in 1 2 3 4 5; do rm -rf "$ROOT" 2>/dev/null && break; sleep 1; done
    [ ! -e "$ROOT" ] || echo "warning: could not remove $ROOT" >&2
  fi
  exit "$rc"
}
trap cleanup EXIT

# run: a command with a clean environment (nothing of the caller's GC_*, BEADS_*,
# BD_*, DOLT_* variables), its own HOME and GC_HOME.
run() {
  env -i PATH="$PATH" HOME="$HOME_DIR" GC_HOME="$GCHOME" "$@"
}
case_() { printf '\n== %s ==\n' "$*"; }
ok() { echo "ok: $*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
expect_contains() { # <text> <needle> <what>
  case "$1" in *"$2"*) ok "$3" ;; *) printf '%s\n' "$1" >&2; fail "$3 (looked for: $2)" ;; esac
}
expect_lacks() { # <text> <needle> <what>
  case "$1" in *"$2"*) printf '%s\n' "$1" >&2; fail "$3 (found: $2)" ;; *) ok "$3" ;; esac
}
sql() { run env DOLT_CLI_PASSWORD= dolt --host 127.0.0.1 --port "$PORT" --no-tls -u root sql -r csv -q "$1" </dev/null; }
project_id_in() { jq -r '.project_id // empty' "$1/.beads/metadata.json"; }
db_identity() { sql "SELECT value FROM \`$1\`.metadata WHERE \`key\`='_project_id'" | tail -n +2; }
db_count() { sql "SHOW DATABASES" | grep -c "^$1\$" || true; }
doctor() {
  [ -d "$1" ] || fail "no directory $1 to run gc doctor in"
  (cd "$1" && run gc doctor --check beads-store </dev/null 2>&1) || true
}
snapshot() { (cd "$1" && find . -mindepth 1 | LC_ALL=C sort); }
# tool_pids: the gc, bd and dolt processes of this proof only, those whose environment
# holds its HOME (every command runs under run(), which sets it), so a gc or dolt that
# another session runs on the same host is not counted.
tool_pids() {
  for n in gc bd dolt; do
    for p in $(pgrep -x "$n" || true); do
      if tr '\0' '\n' <"/proc/$p/environ" 2>/dev/null | grep -qx "HOME=$HOME_DIR"; then echo "$p"; fi
    done
  done | LC_ALL=C sort
}

# pass1 <work dir> <database>: the current gc init, with the beads selector.
pass1() {
  run gc init --from "$SRC" "$1" --name "$CITY_NAME" --skip-provider-readiness --no-start \
    --beads-target external --beads-transport direct \
    --dolt-host 127.0.0.1 --dolt-port "$PORT" --dolt-database "$2" </dev/null 2>&1
}
# pass2 <city dir> <database> <project id>: canonical form, no selector.
pass2() {
  run gc init --from "$SRC" "$1" --name "$CITY_NAME" --skip-provider-readiness --no-start \
    --dolt-host 127.0.0.1 --dolt-port "$PORT" --dolt-database "$2" --dolt-project-id="$3" </dev/null 2>&1
}

# ---------------------------------------------------------------- setup
case_ "setup: a throwaway dolt server on the loopback interface"
printf '[workspace]\nname = "%s"\n' "$CITY_NAME" >"$SRC/city.toml"
run dolt config --global --add user.name example >/dev/null
run dolt config --global --add user.email example@example.com >/dev/null
# no metrics: dolt would spawn a detached "dolt send-metrics" that is not ours to count.
run dolt config --global --add metrics.disabled true >/dev/null
PORT=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
# Not through run(): $! must be the pid of the server itself (env execs dolt), so
# that the kill below stops it and not a subshell around it.
env -i PATH="$PATH" HOME="$HOME_DIR" GC_HOME="$GCHOME" \
  dolt sql-server --host 127.0.0.1 --port "$PORT" --data-dir "$ROOT/dolt" >"$ROOT/server.log" 2>&1 &
SERVER_PID=$!
up=0
for _ in $(seq 1 40); do
  if (exec 3<>"/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then up=1; break; fi
  kill -0 "$SERVER_PID" 2>/dev/null || break
  sleep 0.5
done
[ "$up" = 1 ] || { cat "$ROOT/server.log" >&2; fail "the throwaway server did not come up"; }
echo "server pid $SERVER_PID, 127.0.0.1:$PORT, data in the temporary root"
echo "tools: $(gc version 2>&1 | head -1) | $(bd version 2>&1 | head -1) | $(run dolt version 2>&1 | head -1)"
ENV_SEEN=$(run env | grep -c -E '^(GC_|BEADS_|BD_)' || true)
[ "$ENV_SEEN" = 1 ] || fail "the clean environment still carries GC_/BEADS_/BD_ variables"
ok "the commands see only GC_HOME of the caller's GC_*/BEADS_*/BD_* variables (no real Dolt address)"
expect_contains "$(sql 'SHOW DATABASES')" information_schema "the server answers"

# ------------------------------------------------- the two-pass seed (after)
case_ "after, pass 1: the selector form into a work directory (database example_city2)"
DB=example_city2
mkdir -p "$SEEDTMP"
WORK="$SEEDTMP/first-pass"
CITY="$CITIES/example-city2"
home_before=$(snapshot "$HOME_DIR")
pids_before=$(tool_pids)
out=$(pass1 "$WORK" "$DB") || { printf '%s\n' "$out" >&2; fail "pass 1 failed"; }
printf '%s\n' "$out" | tail -n 3
ID=$(project_id_in "$WORK")
[ -n "$ID" ] || fail "pass 1 left no project_id in .beads/metadata.json"
ok "pass 1 exit 0; project_id read from the work directory: $ID"
expect_contains "$(db_identity "$DB")" "$ID" "the database's _project_id equals the work directory's project_id"
[ "$(db_count "$DB")" = 1 ] || fail "expected one database $DB"
ok "one database $DB on the server"

case_ "leftovers of pass 1 outside its work directory"
home_after=$(snapshot "$HOME_DIR")
echo "new paths under HOME (outside the work directory), cache excluded:"
new_home=$(comm -13 <(printf '%s\n' "$home_before") <(printf '%s\n' "$home_after") | grep -v '/cache' || true)
if [ -n "$new_home" ]; then printf '%s\n' "$new_home" | sed 's/^/  /'; else echo "  (none)"; fi
echo "  (these are bd's per-user files: its event queue, machine id and config; none is a city or a registry entry)"
echo "lock files under HOME (per-user caches and event queues of bd, dolt and gc; nothing holds them once the commands ended):"
locks=$(find "$HOME_DIR" -name '*.lock' | LC_ALL=C sort | sed "s|$HOME_DIR|\$HOME|")
if [ -n "$locks" ]; then printf '%s\n' "$locks" | sed 's/^/  /'; else echo "  (none)"; fi
stray=$(printf '%s\n' "$locks" | grep -v -E '^\$HOME/(\.beads/eventsData|\.dolt/eventsData|\.gc/cache)/' || true)
[ -z "$stray" ] || { printf '%s\n' "$stray" >&2; fail "pass 1 left a lock file outside the per-user caches and event queues"; }
ok "every lock file is in a per-user cache or event queue; none is in the city registry or beside a city"
echo "GC_HOME entries after pass 1 (the registry of cities is cities.toml):"
(cd "$GCHOME" && find . -mindepth 1 -maxdepth 2 | LC_ALL=C sort | sed 's/^/  /')
[ ! -e "$GCHOME/cities.toml" ] || fail "pass 1 registered the city in GC_HOME (cities.toml)"
ok "no city registry entry in GC_HOME after pass 1 (--no-start registers nothing)"
pids_after=$(tool_pids)
new_pids=$(comm -13 <(printf '%s\n' "$pids_before") <(printf '%s\n' "$pids_after") | grep -v -x "$SERVER_PID" || true)
[ -z "$new_pids" ] || { ps -o pid,args -p "$(echo "$new_pids" | paste -sd, -)" >&2 || true; fail "pass 1 left a gc/bd/dolt process running"; }
ok "no gc, bd or dolt process started by pass 1 is still alive (only the throwaway server $SERVER_PID)"
echo "work directory locks and state (all inside the work directory, removed with it):"
(cd "$WORK" && find . -maxdepth 2 \( -name '*.lock' -o -name 'scope-ownership.json' -o -name 'dolt-server.port' \) | LC_ALL=C sort | sed 's/^/  /')
echo "scope ownership of the work directory:"
jq -c '.scopes.city | {scope_path, lifecycle_owner, state}' "$WORK/.gc/scope-ownership.json" | sed -e "s|$ROOT|\$ROOT|g" -e 's/^/  /'

case_ "after, pass 2: the canonical form into the city (no selector, --dolt-project-id)"
out=$(pass2 "$CITY" "$DB" "$ID") || { printf '%s\n' "$out" >&2; fail "pass 2 failed"; }
printf '%s\n' "$out" | tail -n 3
cfg=$(cat "$CITY/.beads/config.yaml")
expect_contains "$cfg" "gc.endpoint_origin: city_canonical" ".beads/config.yaml of the city: gc.endpoint_origin: city_canonical"
echo "city.toml:"; sed 's/^/  /' "$CITY/city.toml"
expect_contains "$(cat "$CITY/city.toml")" "[dolt]" "city.toml has a [dolt] table"
[ ! -e "$CITY/.gc/scope-ownership.json" ] || fail "the city still has a provider ownership journal"
ok "no scope-ownership journal in the city (the store is not owned by bd)"
echo "metadata.json of the city: project_id $(project_id_in "$CITY")"
[ "$(project_id_in "$CITY")" = "$ID" ] || fail "the city carries another project_id"
echo "gc doctor --check beads-store (after):"
d=$(doctor "$CITY"); printf '%s\n' "$d" | sed 's/^/  /'
expect_contains "$d" "store accessible" "after: store accessible"
expect_lacks "$d" "BdStore fallback" "after: no BdStore fallback"

# ----------------------------------------------- the current form (before)
case_ "before: the current form, one gc init with the selector into the city (database example_city1)"
BCITY="$CITIES/example-city1"
out=$(pass1 "$BCITY" example_city1) || { printf '%s\n' "$out" >&2; fail "the current-form init failed"; }
printf '%s\n' "$out" | tail -n 2
echo "ownership journal: $(jq -c '.scopes.city | {lifecycle_owner, state}' "$BCITY/.gc/scope-ownership.json")"
echo "gc doctor --check beads-store (before):"
d=$(doctor "$BCITY"); printf '%s\n' "$d" | sed 's/^/  /'
expect_contains "$d" "BdStore fallback" "before: BdStore fallback"
echo "(outside a git repository the named gate is bd_context_agreement; inside one it is identity_match)"
# A bead written through the city of the current form, to be read back after the re-seed.
KEPT_TITLE="kept across the re-seed"
KEPT_ID=$(cd "$BCITY" && run bd q "$KEPT_TITLE" </dev/null 2>"$ROOT/bd-create.err") || { cat "$ROOT/bd-create.err" >&2; fail "bd could not create a bead in the city of the current form"; }
KEPT_ID=$(printf '%s' "$KEPT_ID" | tail -n 1 | tr -d '[:space:]')
[ -n "$KEPT_ID" ] || fail "bd q printed no bead id"
echo "bead written before the re-seed: $KEPT_ID"
expect_contains "$(sql "SELECT id, title FROM \`example_city1\`.issues WHERE id='$KEPT_ID'")" "$KEPT_TITLE" "the bead is in the database (read by SQL)"

case_ "re-seed over the kept database: the city of the current form is deleted, the database (example_city1) is not"
BID=$(db_identity example_city1 | tr -d '[:space:]')
rm -rf "$BCITY"
mkdir -p "$SEEDTMP"
RWORK="$SEEDTMP/reseed-first-pass"
out=$(pass1 "$RWORK" example_city1) || { printf '%s\n' "$out" >&2; fail "pass 1 on the database of the current form failed"; }
printf '%s\n' "$out" | tail -n 2
RID=$(project_id_in "$RWORK")
[ -n "$RID" ] || fail "pass 1 on the kept database left no project_id"
echo "project_id reported by pass 1 on the kept database: $RID"
expect_contains "$BID" "$RID" "pass 1 reports the identity the kept database already had"
out=$(pass2 "$BCITY" example_city1 "$RID") || { printf '%s\n' "$out" >&2; fail "pass 2 on the kept database failed"; }
printf '%s\n' "$out" | tail -n 1
d=$(doctor "$BCITY"); printf '%s\n' "$d" | sed 's/^/  /'
expect_contains "$d" "store accessible" "re-seed over the kept database: store accessible"
expect_lacks "$d" "BdStore fallback" "re-seed over the kept database: no BdStore fallback"
[ "$(db_count example_city1)" = 1 ] || fail "the re-seed duplicated the database"
expect_contains "$(db_identity example_city1)" "$RID" "the kept database still has its one identity"
expect_contains "$(sql "SELECT id, title FROM \`example_city1\`.issues WHERE id='$KEPT_ID'")" "$KEPT_TITLE" "the bead written before the re-seed is still in the database (read by SQL)"
shown=$(cd "$BCITY" && run bd show "$KEPT_ID" </dev/null 2>&1) || { printf '%s\n' "$shown" >&2; fail "bd cannot read the bead back through the re-seeded city"; }
expect_contains "$shown" "$KEPT_TITLE" "the bead written before the re-seed is read back by bd through the re-seeded city"
rm -rf "$SEEDTMP"

# ------------------------------------------------------------- the replays
case_ "replay A: seed interrupted after the database was created (pass 1 again, fresh work directory, same database)"
rm -rf "$SEEDTMP"; mkdir -p "$SEEDTMP"
set +e; out=$(pass1 "$WORK" "$DB"); rc=$?; set -e
printf '%s\n' "$out" | tail -n 3
echo "pass 1 exit code on an existing database: $rc"
[ "$rc" = 0 ] || fail "pass 1 on an existing database failed: the seed would not be replayable"
ID2=$(project_id_in "$WORK")
echo "project_id reported by the replayed pass 1: $ID2"
[ "$ID2" = "$ID" ] || fail "the replayed pass 1 reported another project_id: the seed would not be replayable"
ok "pass 1 adopts the existing database and reports its own project_id"
[ "$(db_count "$DB")" = 1 ] || fail "the replay duplicated the database"
expect_contains "$(db_identity "$DB")" "$ID" "the database still has one identity, unchanged"

case_ "replay A, pass 2: into an emptied city directory, then the work directory is removed"
rm -rf "$CITY"
out=$(pass2 "$CITY" "$DB" "$ID2") || { printf '%s\n' "$out" >&2; fail "pass 2 of the replay failed"; }
printf '%s\n' "$out" | tail -n 1
rm -rf "$SEEDTMP"
d=$(doctor "$CITY"); printf '%s\n' "$d" | sed 's/^/  /'
expect_contains "$d" "store accessible" "replay A: store accessible, with the work directory gone"

case_ "a property of gc, not of the seed: pass 2 again on an emptied city directory (no new pass 1, the identity of the first one)"
rm -rf "$CITY"
out=$(pass2 "$CITY" "$DB" "$ID") || { printf '%s\n' "$out" >&2; fail "pass 2 failed after the city directory was emptied"; }
printf '%s\n' "$out" | tail -n 1
d=$(doctor "$CITY"); printf '%s\n' "$d" | sed 's/^/  /'
expect_contains "$d" "store accessible" "pass 2 again on an emptied directory: store accessible"
[ "$(db_count "$DB")" = 1 ] || fail "pass 2 again duplicated the database"
ok "pass 2 again: still one database, one identity"

# ----------------------------------- what pass 2 does and does not verify
case_ "pass 2 does not verify the identity or the database (so a wrong id is only seen by doctor)"
out=$(pass2 "$CITIES/wrong-id" "$DB" 00000000-0000-0000-0000-000000000000) && rc=0 || rc=$?
echo "pass 2 with a wrong --dolt-project-id: exit $rc"
[ "$rc" = 0 ] || { printf '%s\n' "$out" >&2; fail "pass 2 with a wrong identity exited $rc: the case below would prove nothing"; }
[ -f "$CITIES/wrong-id/city.toml" ] || fail "pass 2 with a wrong identity exited 0 and made no city"
d=$(doctor "$CITIES/wrong-id"); printf '%s\n' "$d" | tail -n 4 | sed 's/^/  /'
expect_lacks "$d" "store accessible" "a wrong project_id is not 'store accessible' (doctor fails, init does not)"
out=$(pass2 "$CITIES/no-database" example_city_missing "$ID") && rc=0 || rc=$?
echo "pass 2 on a database that does not exist: exit $rc"
[ "$rc" = 0 ] || { printf '%s\n' "$out" >&2; fail "pass 2 on a missing database exited $rc: the case below would prove nothing"; }
[ -f "$CITIES/no-database/city.toml" ] || fail "pass 2 on a missing database exited 0 and made no city"
d=$(doctor "$CITIES/no-database"); printf '%s\n' "$d" | tail -n 3 | sed 's/^/  /'
expect_lacks "$d" "store accessible" "a missing database is not 'store accessible'"
[ "$(db_count example_city_missing)" = 0 ] || fail "pass 2 created a database"
ok "pass 2 created no database: only pass 1 creates one"

# ------------------------------------------------------------------- end
case_ "end: the throwaway server is stopped by its pid and nothing is left"
echo "databases on the server: $(sql 'SHOW DATABASES' | grep '^example' | paste -sd' ' -)"
kill "$SERVER_PID"
for _ in $(seq 1 20); do kill -0 "$SERVER_PID" 2>/dev/null || break; sleep 0.5; done
kill -0 "$SERVER_PID" 2>/dev/null && fail "the throwaway server is still running"
ok "server $SERVER_PID stopped"
SERVER_PID=""
echo
echo "seed-store-proof: every expectation held"
