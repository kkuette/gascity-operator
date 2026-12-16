package cityagent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// stepsEnv is a real cmdSteps wired to the fake binaries, with a log.
type stepsEnv struct {
	t     *testing.T
	cfg   Config
	dir   string // the fake's witnesses
	steps *cmdSteps
	procs *Procs

	mu  sync.Mutex
	log bytes.Buffer
}

// fakeBins makes git, dolt, bd and gc symlinks to the test binary: the fake
// decides who it plays from the name it was started under.
func fakeBins(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, n := range []string{"git", "dolt", "bd", "gc"} {
		if err := os.Symlink(self, filepath.Join(bin, n)); err != nil {
			t.Fatal(err)
		}
	}
	return bin
}

func newStepsEnv(t *testing.T, env map[string]string) *stepsEnv {
	t.Helper()
	bin := fakeBins(t)
	root := t.TempDir()
	cfg := DefaultConfig()
	cfg.CityName = testCity
	cfg.CityDir = filepath.Join(root, "cities", testCity)
	cfg.Source = SourceGit
	cfg.GitURL = "https://git.example.com/team/example-city.git"
	cfg.GitRef = "main"
	cfg.SeedTmpDir = filepath.Join(root, "seed-tmp")
	cfg.StateDir = filepath.Join(root, "state", "city-agent")
	cfg.DoltHost, cfg.DoltPort, cfg.DoltDatabase = "dolt.example.svc", 3307, "example_city"
	cfg.GitBin, cfg.DoltBin, cfg.BdBin, cfg.GCBin = filepath.Join(bin, "git"), filepath.Join(bin, "dolt"), filepath.Join(bin, "bd"), filepath.Join(bin, "gc")
	cfg.CloneTimeout, cfg.InitTimeout, cfg.RegisterTimeout = 10*time.Second, 10*time.Second, 10*time.Second

	dir := fakeEnv(t, "127.0.0.1:0", testCity, env)
	procs := NewProcs()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go procs.ReapLoop(ctx)
	e := &stepsEnv{t: t, cfg: cfg, dir: dir, procs: procs}
	e.steps = &cmdSteps{cfg: cfg, procs: procs, logf: func(f string, a ...any) {
		e.mu.Lock()
		defer e.mu.Unlock()
		fmt.Fprintf(&e.log, f+"\n", a...)
	}}
	return e
}

func (e *stepsEnv) logText() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.log.String()
}

func (e *stepsEnv) fresh() { // a new process of the agent on the same volume
	e.steps = &cmdSteps{cfg: e.cfg, procs: e.procs, logf: e.steps.logf}
}

func TestSeedOnce(t *testing.T) {
	e := newStepsEnv(t, nil)
	ctx := context.Background()
	if err := e.steps.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(e.cfg.StateDir, "seeded")) || !exists(filepath.Join(e.cfg.CityDir, "city.toml")) {
		t.Fatal("marker or city directory missing after the seed")
	}
	if countLines(e.dir, "calls", "git ") != 1 || countLines(e.dir, "calls", "gc init") != 2 {
		t.Fatalf("calls after the first seed (one clone, two gc init passes):\n%s", readFile(e.dir, "calls"))
	}
	// The Pod restarts: a new agent, the same volume.
	e.fresh()
	if err := e.steps.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if countLines(e.dir, "calls", "git ") != 1 || countLines(e.dir, "calls", "gc init") != 2 {
		t.Fatalf("the second run seeded again:\n%s", readFile(e.dir, "calls"))
	}
	if !strings.Contains(e.logText(), "already seeded") {
		t.Fatalf("the log does not say it is already seeded:\n%s", e.logText())
	}
}

// initLines returns the `gc init` lines the fake recorded, in order.
func initLines(dir string) []string {
	var out []string
	for _, l := range strings.Split(readFile(dir, "calls"), "\n") {
		if strings.HasPrefix(l, "gc init") {
			out = append(out, l)
		}
	}
	return out
}

// databaseID returns the identity the fake registry holds for a database.
func databaseID(t *testing.T, dir, name string) string {
	t.Helper()
	id, ok := fakeDatabases(dir)[name]
	if !ok {
		t.Fatalf("the fake registry has no database %q:\n%s", name, readFile(dir, "databases"))
	}
	return id
}

func TestSeedRunsTwoPassesWithTheExpectedFlags(t *testing.T) {
	e := newStepsEnv(t, nil)
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := initLines(e.dir)
	if len(lines) != 2 {
		t.Fatalf("want two gc init passes, got %d:\n%s", len(lines), readFile(e.dir, "calls"))
	}
	repo := filepath.Join(e.cfg.SeedTmpDir, "repo")
	work := filepath.Join(e.cfg.SeedTmpDir, "first-pass")
	endpoint := []string{
		"--name example-city", "--skip-provider-readiness", "--no-start",
		"--dolt-host dolt.example.svc", "--dolt-port 3307", "--dolt-database example_city",
	}

	// Pass 1: the selector, into a work directory under SeedTmpDir, never the city.
	if work == e.cfg.CityDir || filepath.Dir(work) != e.cfg.SeedTmpDir {
		t.Fatalf("test setup: the work directory %s must sit directly under SeedTmpDir", work)
	}
	for _, want := range append([]string{
		"--from " + repo + " " + work + " ",
		"--beads-target external", "--beads-transport direct",
	}, endpoint...) {
		if !strings.Contains(lines[0]+" ", want) {
			t.Errorf("first pass lacks %q:\n%s", want, lines[0])
		}
	}
	if strings.Contains(lines[0], e.cfg.CityDir) || strings.Contains(lines[0], "--dolt-project-id") {
		t.Errorf("the first pass must not touch the city directory nor carry an identity:\n%s", lines[0])
	}

	// Pass 2: the city directory, the identity the first pass created, no selector.
	id := databaseID(t, e.dir, "example_city")
	for _, want := range append([]string{
		"--from " + repo + " " + e.cfg.CityDir + " ",
		"--dolt-project-id=" + id,
	}, endpoint...) {
		if !strings.Contains(lines[1]+" ", want) {
			t.Errorf("second pass lacks %q:\n%s", want, lines[1])
		}
	}
	for _, banned := range []string{"--beads-target", "--beads-transport"} {
		if strings.Contains(lines[1], banned) {
			t.Errorf("the second pass must not carry %s:\n%s", banned, lines[1])
		}
	}
	if strings.HasSuffix(strings.TrimSpace(lines[1]), "--dolt-project-id") || !strings.HasSuffix(lines[1], "--dolt-project-id="+id) {
		t.Errorf("the second pass must end with the identity:\n%s", lines[1])
	}

	// The result is a canonical city and one database.
	if !strings.Contains(readFile(e.cfg.CityDir, ".beads/config.yaml"), "gc.endpoint_origin: city_canonical") {
		t.Errorf("the city has no canonical endpoint")
	}
	if got := strings.Fields(readFile(e.dir, "created")); len(got) != 1 {
		t.Errorf("databases created = %v, want one", got)
	}
	if gitLine := firstWith(readFile(e.dir, "calls"), "git "); !strings.Contains(gitLine, "clone --depth 1 --branch main -- https://git.example.com/team/example-city.git") {
		t.Errorf("unexpected clone line: %s", gitLine)
	}
}

func firstWith(text, prefix string) string {
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	return ""
}

func TestSeedFromASubdirectory(t *testing.T) {
	e := newStepsEnv(t, nil)
	e.cfg.GitPath = "city"
	e.fresh()
	e.steps.cfg = e.cfg
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := initLines(e.dir)
	if len(lines) != 2 {
		t.Fatalf("want two gc init passes:\n%s", readFile(e.dir, "calls"))
	}
	for i, l := range lines {
		if !strings.Contains(l, "--from "+filepath.Join(e.cfg.SeedTmpDir, "repo", "city")+" ") {
			t.Fatalf("pass %d did not get the subdirectory:\n%s", i+1, l)
		}
	}
	e.cfg.GitPath = "missing"
	e.steps.cfg = e.cfg
	_ = os.Remove(filepath.Join(e.cfg.StateDir, "seeded"))
	err := e.steps.Seed(context.Background())
	if err == nil || err.Error() != "the repository has no city.toml at the given path" {
		t.Fatalf("err = %v", err)
	}
}

func TestSeedInterruptedIsRedone(t *testing.T) {
	// Pass 2 is the one that writes into the city directory, so it is the one
	// that leaves debris there.
	e := newStepsEnv(t, map[string]string{"FAKE_GC_INIT_FAIL_PASS": "2"})
	ctx := context.Background()
	// First attempt: the second gc init dies half-way and leaves a file behind.
	if err := e.steps.Seed(ctx); err == nil {
		t.Fatal("the seed must fail when gc init fails")
	}
	if exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Fatal("no marker may be written after a failed seed")
	}
	if !exists(filepath.Join(e.cfg.CityDir, "half-written")) {
		t.Fatal("test setup: the fake should have left debris")
	}
	// Second attempt works: the debris is removed first.
	t.Setenv("FAKE_GC_INIT_FAIL_PASS", "0")
	e.fresh()
	if err := e.steps.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(e.cfg.CityDir, "half-written")) {
		t.Fatal("the debris of the interrupted seed is still there")
	}
	if !exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Fatal("no marker after the successful retry")
	}
}

// seedFails runs one seed that must fail and checks what every failed seed
// has in common: no marker, no work directory left for the supervisor to find.
func seedFails(t *testing.T, e *stepsEnv) error {
	t.Helper()
	err := e.steps.Seed(context.Background())
	if err == nil {
		t.Fatal("the seed must fail")
	}
	if exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Fatal("no marker may be written after a failed seed")
	}
	if exists(e.cfg.SeedTmpDir) {
		t.Fatalf("the scratch directory is still there after a failed seed:\n%s", e.cfg.SeedTmpDir)
	}
	return err
}

func TestSeedFirstPassFailure(t *testing.T) {
	e := newStepsEnv(t, map[string]string{"FAKE_GC_INIT_FAIL_PASS": "1"})
	err := seedFails(t, e)
	if err.Error() != "gc init (first pass) exited with code 1" {
		t.Fatalf("err = %v", err)
	}
	if n := len(initLines(e.dir)); n != 1 {
		t.Fatalf("a failed first pass must not be followed by a second: %d gc init lines\n%s", n, readFile(e.dir, "calls"))
	}
	// The debris of pass 1 went into the work directory, not into the city.
	if exists(filepath.Join(e.cfg.CityDir, "half-written")) {
		t.Fatal("the first pass wrote into the city directory")
	}
}

func TestSeedIdentityReadFailures(t *testing.T) {
	for mode, want := range map[string]string{
		"missing": "the first gc init left no database identity",
		"bad":     "the first gc init left an unreadable database identity",
		"empty":   "the first gc init left an empty database identity",
		"invalid": "the first gc init left an invalid database identity",
	} {
		t.Run(mode, func(t *testing.T) {
			e := newStepsEnv(t, map[string]string{"FAKE_GC_METADATA": mode})
			err := seedFails(t, e)
			if err.Error() != want {
				t.Fatalf("err = %q, want %q", err, want)
			}
			if n := len(initLines(e.dir)); n != 1 {
				t.Fatalf("no second pass without an identity: %d gc init lines", n)
			}
			// The status gets neither the path nor what the file holds; the log keeps the detail.
			for _, leak := range []string{e.cfg.SeedTmpDir, "metadata.json", "not json", "invalid character", "prj x", "--beads-target local"} {
				if strings.Contains(err.Error(), leak) {
					t.Errorf("the error carries %q: %v", leak, err)
				}
			}
			if !strings.Contains(e.logText(), "first pass identity") {
				t.Errorf("the log does not say what went wrong:\n%s", e.logText())
			}
		})
	}
}

func TestSeedSecondPassFailure(t *testing.T) {
	e := newStepsEnv(t, map[string]string{"FAKE_GC_INIT_FAIL_PASS": "2"})
	err := seedFails(t, e)
	if err.Error() != "gc init (second pass) exited with code 1" {
		t.Fatalf("err = %v", err)
	}
	if n := len(initLines(e.dir)); n != 2 {
		t.Fatalf("want both passes to have run: %d gc init lines", n)
	}
	if !exists(filepath.Join(e.cfg.CityDir, "half-written")) {
		t.Fatal("test setup: the fake should have left debris in the city directory")
	}
	// The next attempt, with a healthy gc, completes: the debris is gone, the
	// marker is there, and the database was created once only.
	t.Setenv("FAKE_GC_INIT_FAIL_PASS", "0")
	e.fresh()
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(e.cfg.CityDir, "half-written")) {
		t.Fatal("the debris of the failed second pass is still there")
	}
	if !exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Fatal("no marker after the successful retry")
	}
	if got := strings.Fields(readFile(e.dir, "created")); len(got) != 1 {
		t.Fatalf("databases created = %v, want one", got)
	}
}

// A second pass that fails and returns: the deferred cleanup removes the scratch
// directory, and the replay runs both passes again. The first adopts the
// database and reports its own identity, so there is still one database, one
// identity, and the second pass gets that identity. A kill, which runs no
// deferred cleanup, is TestSeedReplayAfterAKill.
func TestSeedReplayAfterASecondPassFailure(t *testing.T) {
	e := newStepsEnv(t, map[string]string{"FAKE_GC_INIT_FAIL_PASS": "2"})
	seedFails(t, e)
	id := databaseID(t, e.dir, "example_city")
	t.Setenv("FAKE_GC_INIT_FAIL_PASS", "0")
	e.fresh()
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := initLines(e.dir)
	if len(lines) != 4 {
		t.Fatalf("want two passes, then two again: %d gc init lines\n%s", len(lines), readFile(e.dir, "calls"))
	}
	if !strings.Contains(lines[2], "--beads-target external") {
		t.Errorf("the replay must start again from the first pass:\n%s", lines[2])
	}
	if !strings.HasSuffix(lines[3], "--dolt-project-id="+id) {
		t.Errorf("the replayed second pass must carry the original identity %s:\n%s", id, lines[3])
	}
	if dbs := fakeDatabases(e.dir); len(dbs) != 1 || dbs["example_city"] != id {
		t.Errorf("databases = %v, want the one original", dbs)
	}
	if got := strings.Fields(readFile(e.dir, "created")); len(got) != 1 {
		t.Errorf("databases created = %v, want one", got)
	}
	if !exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Error("no marker after the replay")
	}
}

// A seed killed between the passes runs no deferred cleanup: it leaves
// seed-tmp/first-pass complete, and the clone. The real gc refuses to
// initialise a directory that holds a city, and git refuses to clone into a
// directory that is not empty, so the replay works only because the seed
// empties the scratch directory first (the fake refuses the same way).
func TestSeedReplayAfterAKill(t *testing.T) {
	e := newStepsEnv(t, nil)
	work := filepath.Join(e.cfg.SeedTmpDir, "first-pass")
	left := filepath.Join(work, "left-by-the-killed-attempt")
	for _, d := range []string{filepath.Join(work, ".beads"), filepath.Join(work, ".gc"), filepath.Join(e.cfg.SeedTmpDir, "repo", ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, ".beads", "metadata.json"), []byte(`{"database": "example_city", "project_id": "prj-killed"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.cfg.SeedTmpDir, "repo", "stale"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatalf("the replay after a kill must succeed: %v", err)
	}
	id := databaseID(t, e.dir, "example_city")
	if id == "prj-killed" {
		t.Fatal("test setup: the identity of the killed attempt must differ from the new one")
	}
	lines := initLines(e.dir)
	if len(lines) != 2 || !strings.HasSuffix(lines[1], "--dolt-project-id="+id) {
		t.Errorf("the second pass must carry the identity of this attempt (%s), not the one left behind:\n%s", id, readFile(e.dir, "calls"))
	}
	if exists(left) || exists(e.cfg.SeedTmpDir) {
		t.Error("what the killed attempt left in the scratch directory is still there")
	}
	if !exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Error("no marker after the replay")
	}
}

// envWitness returns the line the fake recorded for a pass in "env".
func envWitness(t *testing.T, dir string, pass int) string {
	t.Helper()
	prefix := fmt.Sprintf("pass %d ", pass)
	for _, l := range strings.Split(readFile(dir, "env"), "\n") {
		if strings.HasPrefix(l, prefix) {
			return l
		}
	}
	t.Fatalf("the fake recorded no environment for pass %d:\n%s", pass, readFile(dir, "env"))
	return ""
}

// gc reads GC_BEADS_TARGET, GC_BEADS_TRANSPORT and GC_BEADS_PROJECT_ID when the
// matching flag is absent. The agent's environment comes from the supervisor's
// env, a Secret or the image, so neither pass may pass those variables on.
func TestSeedFirstPassDropsTheBeadsSelectorVariables(t *testing.T) {
	e := newStepsEnv(t, map[string]string{
		"GC_BEADS_TARGET": "local", "GC_BEADS_TRANSPORT": "managed", "GC_BEADS_PROJECT_ID": "prj-from-env",
	})
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := envWitness(t, e.dir, 1), "pass 1 GC_BEADS_TARGET= GC_BEADS_TRANSPORT= GC_BEADS_PROJECT_ID="; got != want {
		t.Errorf("the first pass received %q, want %q", got, want)
	}
}

func TestSeedSecondPassDropsTheBeadsSelectorVariables(t *testing.T) {
	e := newStepsEnv(t, map[string]string{
		"GC_BEADS_TARGET": "external", "GC_BEADS_TRANSPORT": "direct", "GC_BEADS_PROJECT_ID": "prj-from-env",
	})
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, want := envWitness(t, e.dir, 2), "pass 2 GC_BEADS_TARGET= GC_BEADS_TRANSPORT= GC_BEADS_PROJECT_ID="; got != want {
		t.Errorf("the second pass received %q, want %q", got, want)
	}
	lines := initLines(e.dir)
	if len(lines) != 2 {
		t.Fatalf("want two gc init passes, got %d", len(lines))
	}
	for _, banned := range []string{"--beads-target", "--beads-transport"} {
		if strings.Contains(lines[1], banned) {
			t.Errorf("the second pass must not carry %s:\n%s", banned, lines[1])
		}
	}
	if id := databaseID(t, e.dir, "example_city"); !strings.HasSuffix(lines[1], "--dolt-project-id="+id) {
		t.Errorf("the second pass must carry the identity %s, not the one of the environment:\n%s", id, lines[1])
	}
	if !exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Error("no marker after the seed")
	}
}

// A database that exists before the first seed (a City deleted and created
// again over its kept database) is adopted with the identity it has.
func TestSeedAdoptsAnExistingDatabase(t *testing.T) {
	e := newStepsEnv(t, nil)
	if err := os.WriteFile(filepath.Join(e.dir, "databases"), []byte("example_city prj-kept\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	lines := initLines(e.dir)
	if len(lines) != 2 || !strings.HasSuffix(lines[1], "--dolt-project-id=prj-kept") {
		t.Fatalf("the second pass must carry the identity of the kept database:\n%s", readFile(e.dir, "calls"))
	}
	if readFile(e.dir, "created") != "" {
		t.Fatalf("a database was created over the kept one: %s", readFile(e.dir, "created"))
	}
}

// The supervisor registers whatever it finds in the city directory: the work
// directory must be gone when the seed ends, and must never be the city.
func TestSeedLeavesNoWorkDirectory(t *testing.T) {
	e := newStepsEnv(t, nil)
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if exists(e.cfg.SeedTmpDir) {
		t.Fatalf("the scratch directory survived a successful seed")
	}
	for _, f := range []string{"city.toml", ".gc"} {
		if !exists(filepath.Join(e.cfg.CityDir, f)) {
			t.Errorf("the city directory has no %s", f)
		}
	}
	// A file only the first pass writes did not reach the city directory.
	if exists(filepath.Join(e.cfg.CityDir, ".beads", firstPassOnly)) {
		t.Errorf("the city holds a file of the first pass")
	}
}

func TestSeedExistingNeverDeletes(t *testing.T) {
	e := newStepsEnv(t, nil)
	e.cfg.Source = SourceExisting
	e.fresh()
	ctx := context.Background()
	if err := os.MkdirAll(e.cfg.CityDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(e.cfg.CityDir, "precious.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := e.steps.Seed(ctx)
	if err == nil || !strings.Contains(err.Error(), "no city.toml and .gc") {
		t.Fatalf("err = %v", err)
	}
	if !exists(keep) {
		t.Fatal("source.existing deleted a file")
	}
	// Once the directory is a city, it is adopted untouched.
	_ = os.WriteFile(filepath.Join(e.cfg.CityDir, "city.toml"), nil, 0o644)
	_ = os.MkdirAll(filepath.Join(e.cfg.CityDir, ".gc"), 0o755)
	if err := e.steps.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if !exists(keep) || !exists(filepath.Join(e.cfg.StateDir, "seeded")) {
		t.Fatal("adoption touched the directory or forgot the marker")
	}
	if strings.Contains(readFile(e.dir, "calls"), "clone") || strings.Contains(readFile(e.dir, "calls"), "gc init") {
		t.Fatalf("source.existing ran git or gc init:\n%s", readFile(e.dir, "calls"))
	}
}

func TestSeedFailureIsComposedAndTheOutputGoesToTheLog(t *testing.T) {
	e := newStepsEnv(t, map[string]string{"FAKE_GIT_FAIL": "1"})
	err := e.steps.Seed(context.Background())
	if err == nil || err.Error() != "git clone exited with code 128" {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "s3cr3t") || strings.Contains(err.Error(), "403") {
		t.Fatalf("the error carries command output: %v", err)
	}
	log := e.logText()
	if !strings.Contains(log, "returned error: 403") {
		t.Fatalf("the output did not reach the log:\n%s", log)
	}
	if strings.Contains(log, "s3cr3t-token") || strings.Contains(log, "oauth2") {
		t.Fatalf("the log carries a credential:\n%s", log)
	}
}

func TestCloneTimeout(t *testing.T) {
	e := newStepsEnv(t, map[string]string{"FAKE_GIT_HANG": "1"})
	e.cfg.CloneTimeout = 300 * time.Millisecond
	e.steps.cfg = e.cfg
	begin := time.Now()
	err := e.steps.Seed(context.Background())
	if err == nil || err.Error() != "git clone timed out after 300ms" {
		t.Fatalf("err = %v", err)
	}
	if time.Since(begin) > 5*time.Second {
		t.Fatalf("took %s", time.Since(begin))
	}
}

func TestCloneUsesTheCredentialHelperOnlyWhenGiven(t *testing.T) {
	e := newStepsEnv(t, nil)
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readFile(e.dir, "calls"), "credential.helper") {
		t.Fatal("a helper was configured without credentials")
	}
	_ = os.Remove(filepath.Join(e.cfg.StateDir, "seeded"))
	e.cfg.GitCredentials = "/secrets/git"
	e.steps.cfg = e.cfg
	if err := e.steps.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}
	line := ""
	for _, l := range strings.Split(readFile(e.dir, "calls"), "\n") {
		if strings.Contains(l, "credential.helper") {
			line = l
		}
	}
	if !strings.Contains(line, "-c credential.helper= -c credential.helper=!'") || !strings.Contains(line, "git-credential --dir '/secrets/git'") {
		t.Fatalf("unexpected helper configuration: %q", line)
	}
	if strings.Contains(line, "password") {
		t.Fatalf("the command line carries a secret: %q", line)
	}
}

func TestGitCredential(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "username"), []byte("oauth2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "password"), []byte("tok-en\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	GitCredential(dir, "get", &out)
	if out.String() != "username=oauth2\npassword=tok-en\n" {
		t.Fatalf("get printed %q", out.String())
	}
	for _, op := range []string{"store", "erase", ""} {
		out.Reset()
		GitCredential(dir, op, &out)
		if out.Len() != 0 {
			t.Fatalf("%q printed %q", op, out.String())
		}
	}
	out.Reset()
	GitCredential(filepath.Join(dir, "absent"), "get", &out)
	if out.Len() != 0 {
		t.Fatalf("a missing directory printed %q", out.String())
	}
	_ = os.Remove(filepath.Join(dir, "password"))
	GitCredential(dir, "get", &out)
	if out.Len() != 0 {
		t.Fatalf("a missing password printed %q", out.String())
	}
}

func TestIdentitiesAreIdempotent(t *testing.T) {
	e := newStepsEnv(t, map[string]string{"FAKE_BD_FAIL": "1"})
	ctx := context.Background()
	if err := e.steps.Identities(ctx); err != nil {
		t.Fatal(err)
	}
	calls := readFile(e.dir, "calls")
	for _, want := range []string{
		"git config --global user.name Gas City",
		"git config --global user.email gascity@localhost",
		"git config --global --replace-all safe.directory *",
		"dolt config --global --add user.name Gas City",
		"dolt config --global --add user.email gascity@localhost",
		"bd metrics off",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing call %q in:\n%s", want, calls)
		}
	}
	// A second run finds the Dolt values in place and does not add them again.
	if err := e.steps.Identities(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countLines(e.dir, "calls", "dolt config --global --add"); n != 2 {
		t.Fatalf("dolt config --add ran %d times, want 2", n)
	}
}

// With a real Agent: gc register fails with code 1 but the city is in the
// supervisor's list (the v1.5.1 case): the city is registered and no error is
// left behind.
func TestRegisterNonZeroExitTolerated(t *testing.T) {
	h := newHarness(t, map[string]string{"FAKE_GC_REGISTER_EXIT": "1"}, nil)
	bin := fakeBins(t)
	cfg := h.cfg
	cfg.GCBin = filepath.Join(bin, "gc")
	cfg.GitBin, cfg.DoltBin, cfg.BdBin = filepath.Join(bin, "git"), filepath.Join(bin, "dolt"), filepath.Join(bin, "bd")
	cfg.Source = SourceExisting
	cfg.CityDir = filepath.Join(t.TempDir(), testCity)
	cfg.RegisterTimeout = 10 * time.Second
	if err := os.MkdirAll(filepath.Join(cfg.CityDir, ".gc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.CityDir, "city.toml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h.cfg = cfg
	h.a = NewAgent(cfg)
	h.a.logf = t.Logf
	h.start()

	eventually(t, "the city to be registered despite the exit code", 10*time.Second, func() bool { return h.state().Registered })
	eventually(t, "the register error to be cleared", 5*time.Second, func() bool { return h.state().LastError == "" })
	if countLines(h.dir, "calls", "gc register") < 1 {
		t.Fatal("gc register never ran")
	}
	eventually(t, "the city to open", 5*time.Second, func() bool { return h.status("/readyz") == 200 })
	if got := h.state().LastError; got != "" {
		t.Fatalf("LastError = %q", got)
	}
}

// A failed gc register says why: the last useful line of what gc printed, not
// only its exit code.
func TestRegisterErrorCarriesTheCause(t *testing.T) {
	for _, c := range []struct {
		name, output, want string
		absent             string
	}{
		{"the reason is the last line",
			"registering /gc/cities/example-city\nloading city.toml: parsing config: toml: line 334: expected value\n\n",
			"gc register exited with code 1: loading city.toml: parsing config: toml: line 334: expected value", ""},
		{"a rule after it is skipped", "gc: cannot register: city.toml is invalid\n----------\n", "gc register exited with code 1: gc: cannot register: city.toml is invalid", ""},
		{"credentials of a URL are removed", "fatal: cannot read https://user:s3cr3t-tok@git.example.com/x.git\n",
			"gc register exited with code 1: fatal: cannot read https://***@git.example.com/x.git", "s3cr3t-tok"},
		{"no output, no cause", "", "gc register exited with code 1", ""},
		{"colours are dropped", "\x1b[31merror:\x1b[0m the city is locked\n", "gc register exited with code 1: error: the city is locked", "\x1b"},
	} {
		t.Run(c.name, func(t *testing.T) {
			env := map[string]string{"FAKE_GC_REGISTER_EXIT": "1"}
			if c.output != "" {
				env["FAKE_GC_REGISTER_OUTPUT"] = c.output
			}
			e := newStepsEnv(t, env)
			err := e.steps.Register(context.Background())
			if err == nil || err.Error() != c.want {
				t.Fatalf("Register() = %v\nwant %q", err, c.want)
			}
			if c.absent != "" && strings.Contains(err.Error(), c.absent) {
				t.Fatalf("the error holds %q: %v", c.absent, err)
			}
		})
	}

	// A register that succeeds is silent, whatever it printed.
	e := newStepsEnv(t, map[string]string{"FAKE_GC_REGISTER_OUTPUT": "warning: something\n"})
	if err := e.steps.Register(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestIdentitiesCreateHome(t *testing.T) {
	e := newStepsEnv(t, nil)
	home := filepath.Join(t.TempDir(), "gc", "home")
	t.Setenv("HOME", home)
	if err := e.steps.Identities(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !exists(home) {
		t.Fatal("HOME was not created")
	}
}
