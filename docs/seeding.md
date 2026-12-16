# Seeding a city: the two `gc init` passes

This page goes with section 4, "A Dolt and a city", of the install guide (`install.md`), at
**What the seed does**, and with step 4, "Seed overlay", of §10.4 "The city agent" in `design.md`.

A city seeded in one pass with the beads selector (`--beads-target external --beads-transport direct`)
has a store that belongs to `bd`: `gc` has no canonical endpoint to probe and serves the city through
the fork-per-operation fallback (`gc doctor --check beads-store` reports `BdStore fallback`). The
two-pass seed gives the city a canonical endpoint, so `gc doctor --check beads-store` reports
`store accessible`.

## What the two passes do

On the first start, the agent clones the repository (`git clone --depth 1 --branch <ref>`) and builds
the city directory with two `gc init` passes:

1. **First pass**, into `/gc/seed-tmp/first-pass` (never the city directory): `gc init --from
   <clone>/<path> /gc/seed-tmp/first-pass --no-start --skip-provider-readiness --beads-target external
   --beads-transport direct --dolt-host <the Dolt Service> --dolt-port 3307 --dolt-database <db>`. It
   creates the database and its identity. The agent reads `project_id` from `.beads/metadata.json` of
   that directory.
2. **Second pass**, into `/gc/cities/<name>`: the same `gc init --from`, without the two `--beads-*`
   flags and with `--dolt-project-id <that project_id>`. It adopts the database and gives the city a
   canonical endpoint (`gc.endpoint_origin: city_canonical` in `.beads/config.yaml`, a `[dolt]` table
   in `city.toml`).

Both passes run with `GC_BEADS_TARGET`, `GC_BEADS_TRANSPORT` and `GC_BEADS_PROJECT_ID` removed from
the agent's environment: `gc` reads them when the matching flag is absent, so they have no effect on
the seed, whatever the supervisor's `env`, a Secret in `envFrom` or the image sets.

The second pass does not check the identity or the database itself: `gc init` exits 0 with a missing
database or a wrong identity, and only `gc doctor` fails. The identity read of the first pass is the
seed's only guard. If `gc doctor --check beads-store` does not report `store accessible` on a new
city, look at the log of both passes.

## Marker, timing and hygiene

Only after both passes does the agent write the marker (`/gc/state/city-agent/seeded`); it never seeds
again, whatever happens to the Pod.

The first pass leaves no city, registry entry or process outside its directory (only per-user files
under `HOME`: the event queues of `bd` and `dolt` and the pack cache of `gc`, each with its lock file,
which nothing holds once the command ended), and `/gc/seed-tmp` is removed at the start of every
attempt and at its end.

If the agent dies in the middle, the next start removes what the interrupted seed left and starts over
with both passes: the first pass on a database that already exists reports the identity the database
already has, so no second database and no second identity appear. With `source.existing` the seed
never removes anything.

A clone that cannot be made, or a `gc init` that fails, is retried every minute, and the message
appears in `status.lastError`, which names the pass (`first pass`, `second pass`) or the identity
read. Limits: 5 minutes for the clone, 10 for each `gc init` pass, 5 for `gc register`: the defaults
of the agent's flags, not yet settable from the `City`.

## A city seeded by an older operator

A city seeded by an older operator (one `gc init` with the two `--beads-*` flags into the city
directory) stays on the fallback: it cannot be converted in place (`gc beads city use-external`
refuses it). It has to be seeded again, and the seed runs only when the marker is absent: changing
`dolt.database` on the existing `City` seeds nothing. Delete the `City` **and its claim**
(`data-<city>-0`, section 7, "Delete a `City`" of `install.md`), then create it again. With the same
`dolt.database` the first pass adopts the database the older seed made, with its identity, and keeps
its beads (`hack/seed-store-proof.sh`, "re-seed over the kept database": a bead written before the
re-seed is read back after it, by SQL and by `bd show`; `store accessible`, one database, one
identity). A new `dolt.database` leaves the beads in the old database, which nothing uses any more;
dropping the database first loses them.

## Troubleshooting

| Symptom | What to do |
|---|---|
| `Seeding` for a long time, `lastError` set | `kubectl logs example-city-0 -c gc`: the clone or `gc init` output is there, and `lastError` names the step: `gc init (first pass)`, the identity read of the first pass, or `gc init (second pass)`. Private repository: `credentialsSecretRef`. `gc init --from` refuses some sources (a `city.toml` that reserves a bead prefix, for instance) |
| `gc doctor --check beads-store` reports `BdStore fallback` | the city was seeded by an older operator, with a single `gc init`: the store works but `gc` cannot verify it, and it cannot be converted in place. Delete the `City` and its claim, then create it again with the same `dolt.database`: the seed adopts the database and keeps its beads. Changing `dolt.database` on the existing `City` seeds nothing, because the marker is still there (section 4, "What the seed does"; section 7, "Delete a `City`") |

## Proof

`hack/seed-store-proof.sh` plays both forms (the one-pass selector seed and the two-pass seed) and
the replays of an interrupted seed against a throwaway loopback Dolt (`mktemp -d`, free port,
`env -i`), with the real `gc`, `bd` and `dolt`; it needs `gc`, `bd`, `dolt`, `python3` and `jq` on
the `PATH` and nothing else: no cluster, no network, no supervisor. It exits 0 when every expectation
holds. It was run with `gc` built from the `ville/main` branch of the fork (section 2 of
`install.md`), not from `main`.

What the operator asks of `gc`: the seed relies on `gc init --from DIR TARGET --name
--skip-provider-readiness --no-start --beads-target external --beads-transport direct
--dolt-host/port/database` for the first pass, then the same without the two `--beads-*` flags and
with `--dolt-project-id` for the second (`--no-start` skips registration and supervisor start):
flags present in `gc` v1.5.1 (`--dolt-project-id` too) and in `main` (read in the code; the proof ran
on `ville/main`).

For a new city, the sequence of §10.4 of `design.md` is therefore established: pass 1 with the
selector in a work directory creates the database and its identity; pass 2 without the selector, with
`--dolt-project-id`, adopts it; pass 2 checks neither the database nor the identity;
`hack/seed-store-proof.sh` runs it against a throwaway Dolt.
