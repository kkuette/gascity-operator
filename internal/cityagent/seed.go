package cityagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The seeded marker lives in StateDir, outside gc's own directory (GC_HOME),
// because gc owns that one. Its presence means: the city directory was
// created completely, never touch it again.
func (s *cmdSteps) markerPath() string { return filepath.Join(s.cfg.StateDir, "seeded") }

func (s *cmdSteps) writeMarker() error {
	if err := os.MkdirAll(s.cfg.StateDir, 0o755); err != nil {
		return fmt.Errorf("cannot create the agent's state directory")
	}
	if err := os.WriteFile(s.markerPath(), []byte("seeded\n"), 0o644); err != nil {
		return fmt.Errorf("cannot write the seeded marker")
	}
	return nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Seed creates the city directory, once.
//
//   - source=existing: the directory must already hold city.toml and .gc/.
//     Nothing in it is ever touched or deleted.
//   - source=git: the repository is cloned shallowly into a scratch directory
//     and two `gc init --from` passes build the city directory from it (see
//     seedFromGit). Without the marker, whatever is in the city directory is
//     the debris of an interrupted seed (only the agent writes there) and is
//     removed first.
func (s *cmdSteps) Seed(ctx context.Context) error {
	if exists(s.markerPath()) {
		s.logf("already seeded: leaving %s alone", s.cfg.CityDir)
		return nil
	}
	if s.cfg.Source == SourceExisting {
		if !exists(filepath.Join(s.cfg.CityDir, "city.toml")) || !exists(filepath.Join(s.cfg.CityDir, ".gc")) {
			return errors.New("source.existing: the city directory has no city.toml and .gc to adopt")
		}
		s.logf("adopting the existing city directory %s", s.cfg.CityDir)
		return s.writeMarker()
	}
	return s.seedFromGit(ctx)
}

func (s *cmdSteps) seedFromGit(ctx context.Context) error {
	if err := emptyDir(s.cfg.CityDir); err != nil {
		return fmt.Errorf("cannot clear the debris of an interrupted seed")
	}
	if err := os.RemoveAll(s.cfg.SeedTmpDir); err != nil {
		return fmt.Errorf("cannot clear the scratch directory")
	}
	if err := os.MkdirAll(s.cfg.SeedTmpDir, 0o755); err != nil {
		return fmt.Errorf("cannot create the scratch directory")
	}
	defer os.RemoveAll(s.cfg.SeedTmpDir)
	clone := filepath.Join(s.cfg.SeedTmpDir, "repo")

	args := []string{s.cfg.GitBin}
	if s.cfg.GitCredentials != "" {
		self, err := os.Executable()
		if err != nil {
			return errors.New("cannot find the agent's own path for the git credential helper")
		}
		// The first, empty value resets any helper configured elsewhere.
		args = append(args,
			"-c", "credential.helper=",
			"-c", "credential.helper=!"+shellQuote(self)+" git-credential --dir "+shellQuote(s.cfg.GitCredentials),
		)
	}
	args = append(args, "clone", "--depth", "1", "--branch", s.cfg.GitRef, "--", s.cfg.GitURL, clone)
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if err := s.must(ctx, s.cfg.CloneTimeout, "git clone", Spec{Path: s.cfg.GitBin, Args: args, Env: env}); err != nil {
		return err
	}

	src := clone
	if p := filepath.Clean(s.cfg.GitPath); s.cfg.GitPath != "" && p != "." {
		src = filepath.Join(clone, p)
	}
	if rel, err := filepath.Rel(clone, src); err != nil || strings.HasPrefix(rel, "..") {
		return errors.New("the git path points outside the repository")
	}
	if !exists(filepath.Join(src, "city.toml")) {
		return errors.New("the repository has no city.toml at the given path")
	}

	// The seed takes two `gc init` passes, because no single one gives the
	// city a store gc can verify:
	//
	//   - With the beads selector (--beads-target external) gc creates the
	//     database and its identity, but the store it leaves is owned by bd,
	//     and gc runs the city on its fork-per-operation fallback.
	//   - Without the selector, gc writes the canonical endpoint
	//     (gc.endpoint_origin: city_canonical), but it only adopts a database
	//     that exists and is given its identity (--dolt-project-id); it creates
	//     neither, and gc init itself checks neither the database nor the
	//     identity (it exits 0 with a missing database or a wrong identity;
	//     only gc doctor --check beads-store fails). The identity read from
	//     pass 1 is the seed's only guard.
	//
	// So pass 1 is the selector form, into a work directory under SeedTmpDir
	// (never the city directory, so the supervisor never sees it): it creates
	// the database. The identity is read from the work directory, and pass 2
	// builds the city directory from it without the selector. The work
	// directory goes with SeedTmpDir, at every start and when this function
	// returns. The marker is written after pass 2 only.
	//
	// Replay: nothing is persisted between attempts. An attempt interrupted
	// between the passes, or during pass 2, leaves the database and no marker;
	// the next one empties the city directory and runs both passes again. Pass 1
	// on a database that exists adopts it and reports its own identity (observed
	// with gc, hack/seed-store-proof.sh), so there is still one database and one
	// identity. Each pass keeps the full InitTimeout.
	work := filepath.Join(s.cfg.SeedTmpDir, "first-pass")
	dolt := []string{
		"--dolt-host", s.cfg.DoltHost, "--dolt-port", fmt.Sprint(s.cfg.DoltPort),
		"--dolt-database", s.cfg.DoltDatabase,
	}

	// gc reads the beads selectors from its environment when the matching flag
	// is absent, and the agent's environment is not the seed's to trust (it
	// comes from the supervisor's env, a Secret, the image). Both passes run
	// without them, so that only the flags above decide the form of each pass.
	gcEnv := seedEnv()

	// Each argument list is built on its own backing array.
	first := append([]string{
		s.cfg.GCBin, "init", "--from", src, work,
		"--name", s.cfg.CityName,
		"--skip-provider-readiness", "--no-start",
		"--beads-target", "external", "--beads-transport", "direct",
	}, dolt...)
	if err := s.must(ctx, s.cfg.InitTimeout, "gc init (first pass)", Spec{Path: s.cfg.GCBin, Args: first, Env: gcEnv}); err != nil {
		return err
	}

	id, err := s.readProjectID(filepath.Join(work, ".beads", "metadata.json"))
	if err != nil {
		return err
	}

	second := append(append([]string{
		s.cfg.GCBin, "init", "--from", src, s.cfg.CityDir,
		"--name", s.cfg.CityName,
		"--skip-provider-readiness", "--no-start",
	}, dolt...), "--dolt-project-id="+id)
	if err := s.must(ctx, s.cfg.InitTimeout, "gc init (second pass)", Spec{Path: s.cfg.GCBin, Args: second, Env: gcEnv}); err != nil {
		return err
	}

	// The work directory goes with SeedTmpDir, at the defer above.
	return s.writeMarker()
}

// beadsSelectorVars are the variables gc falls back on when the matching
// `gc init` flag is absent (pick(flag, env) in its resolveHostedDoltInitOptions).
var beadsSelectorVars = []string{"GC_BEADS_TARGET", "GC_BEADS_TRANSPORT", "GC_BEADS_PROJECT_ID"}

// seedEnv is the environment of both `gc init` passes: the agent's own, without
// the beads selectors. It is never nil (a nil Spec.Env means os.Environ()).
// Everything else stays, such as the Dolt credentials.
func seedEnv() []string {
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(beadsSelectorVars, key) {
			env = append(env, kv)
		}
	}
	return env
}

// projectIDChars is what a database identity may be made of.
var projectIDChars = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// readProjectID reads the identity of the database from the metadata file
// that the first pass left in its work directory. The errors are composed
// sentences: they name neither the path nor what the file holds, and reach
// the status; the detail goes to the log only.
func (s *cmdSteps) readProjectID(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		s.logf("first pass identity: cannot read %s: %v", path, err)
		return "", errors.New("the first gc init left no database identity")
	}
	var meta struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(data, &meta); err != nil {
		s.logf("first pass identity: cannot parse %s: %v", path, err)
		return "", errors.New("the first gc init left an unreadable database identity")
	}
	id := strings.TrimSpace(meta.ProjectID)
	if id == "" {
		s.logf("first pass identity: %s has an empty project_id", path)
		return "", errors.New("the first gc init left an empty database identity")
	}
	// The identity goes onto the command line of pass 2: only the characters
	// of an identifier get there. Its value stays out of the status and the log.
	if !projectIDChars.MatchString(id) {
		s.logf("first pass identity: %s has a project_id with characters outside [A-Za-z0-9._-]", path)
		return "", errors.New("the first gc init left an invalid database identity")
	}
	return id, nil
}

// emptyDir removes everything inside dir, and the directory itself stays. A
// missing directory is fine.
func emptyDir(dir string) error {
	if dir == "" || dir == "/" || filepath.Dir(dir) == dir {
		return errors.New("refusing to empty " + dir)
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// shellQuote quotes s for a POSIX shell, which is how git runs a helper
// whose command starts with "!".
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
