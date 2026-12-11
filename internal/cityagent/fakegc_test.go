package cityagent

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The fake gc is the test binary itself, started again with FAKE_GC=1. It
// stands in for gc (and, from the next commit, for git): a shell script cannot
// serve HTTP without python3 or nc, which the build host may not have, and a
// re-executed test binary has no dependency at all. This is the pattern of the
// standard library's helper processes.
//
// The fake is driven by environment variables:
//
//	FAKE_GC_DIR         a directory where it writes its witnesses: calls (one line
//	                    per run), runs, pid, term, health-hits; and where the test
//	                    creates "registered" to make the city appear
//	FAKE_GC_ADDR        address `supervisor run` listens on
//	FAKE_GC_CITY        the city name it lists once "registered" exists
//	FAKE_GC_VERSION     the version /health reports (default v9.9.9)
//	FAKE_GC_OPEN_MS     milliseconds after "registered" until the city route is 200
//	FAKE_GC_EXIT_MS     exit with code 3 after this long ...
//	FAKE_GC_EXIT_RUNS   ... during the first N runs only
//	FAKE_GC_IGNORE_TERM ignore SIGTERM
//	FAKE_GC_STOP_MS     on SIGTERM, `supervisor run` closes its socket at once and
//	                    leaves this many milliseconds later (gc releases the socket
//	                    before it is done stopping)
//	FAKE_GC_REGISTER_SPAWN
//	                    `register` stays running, then starts a detached
//	                    `supervisor run`, as the real one does when it finds no
//	                    supervisor: "term" waits until the running one is stopping,
//	                    "delay" waits for the witness "go", then FAKE_GC_REGISTER_DELAY_MS. The witness
//	                    "spawned" says it did.
//	FAKE_GC_REGISTER_OUTPUT
//	                    `register` prints this text on its standard error (with
//	                    FAKE_GC_REGISTER_EXIT, the exit code it ends with)
//	FAKE_GC_CITY_ERROR  the city fails to load: /v0/cities carries this text in
//	                    the "error" field of the city and its route stays 404,
//	                    until the test creates "healed" in FAKE_GC_DIR
//	FAKE_GC_INIT_FAIL   every `init` writes DEST/half-written and exits 1
//	FAKE_GC_INIT_FAIL_PASS
//	                    1 or 2: only that pass of the seed fails this way (pass 1
//	                    has the beads selector, pass 2 has --dolt-project-id)
//	FAKE_GC_METADATA    pass 1 exits 0 but leaves DEST/.beads/metadata.json
//	                    "missing", "bad" (not JSON), "empty" (empty project_id) or
//	                    "invalid" (a project_id with characters outside an identifier)
//
// The fake also records, per `init` pass, the three variables gc reads in place
// of its beads flags: "env" holds one line per pass, "pass N GC_BEADS_TARGET=...
// GC_BEADS_TRANSPORT=... GC_BEADS_PROJECT_ID=...".
//
// Pass 1 and pass 2 share a database registry in FAKE_GC_DIR: "databases"
// (name and project_id per line) and "created" (one line per database created).
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_GC") == "1" {
		os.Exit(fakeMain(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeMain(args []string) int {
	dir := os.Getenv("FAKE_GC_DIR")
	role := filepath.Base(os.Args[0])
	switch role {
	case "git", "dolt", "bd":
	default:
		role = "gc"
	}
	if dir != "" {
		f, err := os.OpenFile(filepath.Join(dir, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintln(f, role+" "+strings.Join(args, " "))
			f.Close()
		}
	}
	if len(args) == 0 {
		return 2
	}
	switch role {
	case "git":
		return fakeGit(args)
	case "dolt":
		return fakeDolt(dir, args)
	case "bd":
		if os.Getenv("FAKE_BD_FAIL") == "1" {
			return 1
		}
		return 0
	}
	switch args[0] {
	case "supervisor":
		return fakeSupervisor(dir)
	case "init":
		return fakeInit(dir, args)
	case "register":
		_ = os.WriteFile(filepath.Join(dir, "registered"), nil, 0o644)
		if out := os.Getenv("FAKE_GC_REGISTER_OUTPUT"); out != "" {
			fmt.Fprint(os.Stderr, out)
		}
		if mode := os.Getenv("FAKE_GC_REGISTER_SPAWN"); mode != "" {
			return fakeRegisterSpawn(dir, mode)
		}
		return envInt("FAKE_GC_REGISTER_EXIT")
	case "exit1":
		return 1
	case "orphan":
		// Start a grandchild and leave without waiting for it: the grandchild
		// is orphaned and goes to the nearest subreaper.
		c := exec.Command(os.Args[0], "sleeper")
		c.Env = os.Environ()
		if err := c.Start(); err != nil {
			return 2
		}
		fmt.Println(c.Process.Pid)
		return 0
	case "sleeper":
		time.Sleep(400 * time.Millisecond)
		return 0
	}
	return 2
}

// fakeGit knows `config` and `clone`. A clone makes a repository holding a
// city at its root and another under city/, and fails or hangs on request.
func fakeGit(args []string) int {
	for _, a := range args {
		if a == "clone" {
			if os.Getenv("FAKE_GIT_HANG") == "1" {
				time.Sleep(30 * time.Second)
			}
			if os.Getenv("FAKE_GIT_FAIL") == "1" {
				fmt.Fprintln(os.Stderr, "fatal: unable to access 'https://oauth2:s3cr3t-token@git.example.com/team/example-city.git/': The requested URL returned error: 403")
				return 128
			}
			dest := args[len(args)-1]
			// Like git: a destination that exists and is not empty is refused.
			if entries, err := os.ReadDir(dest); err == nil && len(entries) > 0 {
				fmt.Fprintf(os.Stderr, "fatal: destination path '%s' already exists and is not an empty directory.\n", dest)
				return 128
			}
			_ = os.MkdirAll(filepath.Join(dest, ".git"), 0o755)
			_ = os.MkdirAll(filepath.Join(dest, "city"), 0o755)
			_ = os.WriteFile(filepath.Join(dest, "city.toml"), []byte("[workspace]\n"), 0o644)
			_ = os.WriteFile(filepath.Join(dest, "city", "city.toml"), []byte("[workspace]\n"), 0o644)
			return 0
		}
	}
	return 0
}

func fakeDolt(dir string, args []string) int {
	// dolt config --global --get K prints the value that --add stored.
	store := filepath.Join(dir, "dolt-config")
	last := args[len(args)-1]
	switch {
	case contains(args, "--get"):
		b, err := os.ReadFile(store + "-" + last)
		if err != nil {
			return 1
		}
		fmt.Print(string(b))
		return 0
	case contains(args, "--add"):
		_ = os.WriteFile(store+"-"+args[len(args)-2], []byte(last+"\n"), 0o644)
	}
	return 0
}

func contains(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

// flagValue returns the argument that follows the flag name, or "".
func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v
		}
	}
	return ""
}

// fakeInit stands for `gc init --from SRC DEST ...`: it checks that SRC has a
// city.toml and creates DEST with city.toml and .gc/. It tells the two passes
// of the seed apart by their flags:
//
//   - the selector (--beads-target) is pass 1: it creates the database named
//     by --dolt-database in the fake registry (or adopts it, with its own
//     identity, if it exists) and leaves its identity in DEST/.beads/metadata.json;
//   - --dolt-project-id without the selector is pass 2: it needs the database
//     and the identity to match, and gives DEST a canonical endpoint
//     (.beads/config.yaml). The real gc is less strict: it exits 0 whatever the
//     identity and the database, and only `gc doctor` tells. The fake stays
//     stricter so that a unit test catches a wrong identity;
//   - any other init keeps the plain behaviour (city.toml and .gc/ only).
func fakeInit(dir string, args []string) int {
	for i, a := range args {
		if a == "--from" && i+2 < len(args) {
			src, dest := args[i+1], args[i+2]
			b, err := os.ReadFile(filepath.Join(src, "city.toml"))
			if err != nil {
				fmt.Fprintln(os.Stderr, "gc init --from: source has no city.toml")
				return 1
			}
			pass := 0
			switch {
			case flagValue(args, "--beads-target") != "":
				pass = 1
			case flagValue(args, "--dolt-project-id") != "":
				pass = 2
			}
			if pass != 0 {
				appendLine(dir, "env", fmt.Sprintf("pass %d %s", pass, selectorWitness()))
			}
			if os.Getenv("FAKE_GC_INIT_FAIL") == "1" || (pass != 0 && os.Getenv("FAKE_GC_INIT_FAIL_PASS") == strconv.Itoa(pass)) {
				_ = os.MkdirAll(dest, 0o755)
				_ = os.WriteFile(filepath.Join(dest, "half-written"), nil, 0o644)
				return 1
			}
			switch pass {
			case 1:
				return fakeInitPass1(dir, args, dest, b)
			case 2:
				return fakeInitPass2(dir, args, dest, b)
			}
			_ = os.MkdirAll(filepath.Join(dest, ".gc"), 0o755)
			_ = os.WriteFile(filepath.Join(dest, "city.toml"), b, 0o644)
			return 0
		}
	}
	return 2
}

// selectorWitness is what the fake gc received in the three variables gc reads
// when the matching flag is absent, one "NAME=value" per variable (empty if unset).
func selectorWitness() string {
	var kv []string
	for _, k := range []string{"GC_BEADS_TARGET", "GC_BEADS_TRANSPORT", "GC_BEADS_PROJECT_ID"} {
		kv = append(kv, k+"="+os.Getenv(k))
	}
	return strings.Join(kv, " ")
}

// fakeDatabases reads the fake registry: "<name> <project_id>" per line.
func fakeDatabases(dir string) map[string]string {
	dbs := map[string]string{}
	for _, l := range strings.Split(readFile(dir, "databases"), "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			dbs[f[0]] = f[1]
		}
	}
	return dbs
}

// firstPassOnly is a file the fake pass 1 writes into its .beads directory and
// the fake pass 2 never does.
const firstPassOnly = "first-pass-only"

// fakeInitPass1 creates the database, or adopts an existing one with its own
// identity (what the real gc does, see hack/seed-store-proof.sh). A database
// created is also written to "created", so that a test can tell a database
// created twice from one adopted twice.
func fakeInitPass1(dir string, args []string, dest string, cityToml []byte) int {
	name := flagValue(args, "--dolt-database")
	if name == "" {
		fmt.Fprintln(os.Stderr, "gc init: no --dolt-database")
		return 1
	}
	// Like gc: a directory that already holds a city is refused.
	if exists(filepath.Join(dest, ".gc")) {
		fmt.Fprintln(os.Stderr, "gc init: already initialized")
		return 1
	}
	dbs := fakeDatabases(dir)
	id, ok := dbs[name]
	if !ok {
		id = fmt.Sprintf("prj-%d", len(dbs)+1)
		appendLine(dir, "databases", name+" "+id)
		appendLine(dir, "created", name)
	}
	_ = os.MkdirAll(filepath.Join(dest, ".gc"), 0o755)
	_ = os.MkdirAll(filepath.Join(dest, ".beads"), 0o755)
	_ = os.WriteFile(filepath.Join(dest, "city.toml"), cityToml, 0o644)
	// A file only pass 1 writes: a test that finds it in the city knows the
	// work directory leaked into it.
	_ = os.WriteFile(filepath.Join(dest, ".beads", firstPassOnly), nil, 0o644)
	meta := filepath.Join(dest, ".beads", "metadata.json")
	switch os.Getenv("FAKE_GC_METADATA") {
	case "missing":
	case "bad":
		_ = os.WriteFile(meta, []byte("{not json"), 0o644)
	case "empty":
		_ = os.WriteFile(meta, []byte(`{"database": "`+name+`", "project_id": ""}`), 0o644)
	case "invalid":
		_ = os.WriteFile(meta, []byte(`{"database": "`+name+`", "project_id": "prj x; --beads-target local"}`), 0o644)
	default:
		_ = os.WriteFile(meta, []byte(`{"database": "`+name+`", "project_id": "`+id+`"}`), 0o644)
	}
	return 0
}

// fakeInitPass2 adopts a database: it fails if the database does not exist or
// if the identity given is not the database's.
func fakeInitPass2(dir string, args []string, dest string, cityToml []byte) int {
	name := flagValue(args, "--dolt-database")
	id, ok := fakeDatabases(dir)[name]
	if !ok {
		fmt.Fprintln(os.Stderr, "gc init: database does not exist")
		return 1
	}
	if got := flagValue(args, "--dolt-project-id"); got != id {
		fmt.Fprintln(os.Stderr, "gc init: project id does not match the database")
		return 1
	}
	_ = os.MkdirAll(filepath.Join(dest, ".gc"), 0o755)
	_ = os.MkdirAll(filepath.Join(dest, ".beads"), 0o755)
	_ = os.WriteFile(filepath.Join(dest, "city.toml"), cityToml, 0o644)
	_ = os.WriteFile(filepath.Join(dest, ".beads", "config.yaml"), []byte("gc.endpoint_origin: city_canonical\n"), 0o644)
	return 0
}

func appendLine(dir, name, line string) {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

func envInt(name string) int {
	n, _ := strconv.Atoi(os.Getenv(name))
	return n
}

// fakeRegisterSpawn is `gc register` finding no supervisor and starting one,
// detached (its own session), as ensureSupervisorRunning does.
func fakeRegisterSpawn(dir, mode string) int {
	switch mode {
	case "term":
		for i := 0; i < 2000; i++ {
			if _, err := os.Stat(filepath.Join(dir, "term")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
	case "delay":
		// Starts counting once the test writes "go", just before it stops the
		// supervisor, so that the delay does not depend on how fast the test is.
		seen := false
		for i := 0; i < 2000 && !seen; i++ {
			if _, err := os.Stat(filepath.Join(dir, "go")); err == nil {
				seen = true
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !seen {
			return 3 // no witness: the test never began, so nothing is started
		}
		time.Sleep(time.Duration(envInt("FAKE_GC_REGISTER_DELAY_MS")) * time.Millisecond)
	}
	_ = os.WriteFile(filepath.Join(dir, "spawned"), nil, 0o644)
	c := exec.Command(os.Args[0], "supervisor", "run")
	c.Env = os.Environ()
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return 2
	}
	return 0
}

func fakeSupervisor(dir string) int {
	// Like gc, it leaves at once, with code 1, when another one holds the place.
	ln, err := net.Listen("tcp", os.Getenv("FAKE_GC_ADDR"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gc supervisor: supervisor already running")
		return 1
	}
	runs := 1
	if b, err := os.ReadFile(filepath.Join(dir, "runs")); err == nil {
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		runs = n + 1
	}
	_ = os.WriteFile(filepath.Join(dir, "runs"), []byte(strconv.Itoa(runs)), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o644)

	version := os.Getenv("FAKE_GC_VERSION")
	if version == "" {
		version = "v9.9.9"
	}
	city := os.Getenv("FAKE_GC_CITY")
	registeredAt := func() (time.Time, bool) {
		st, err := os.Stat(filepath.Join(dir, "registered"))
		if err != nil {
			return time.Time{}, false
		}
		return st.ModTime(), true
	}
	// loadError is what gc keeps for a city whose configuration does not load.
	loadError := func() string {
		if _, err := os.Stat(filepath.Join(dir, "healed")); err == nil {
			return ""
		}
		return os.Getenv("FAKE_GC_CITY_ERROR")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if f, err := os.OpenFile(filepath.Join(dir, "health-hits"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			f.WriteString("x")
			f.Close()
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "version": version})
	})
	mux.HandleFunc("GET /v0/cities", func(w http.ResponseWriter, r *http.Request) {
		items := []map[string]any{}
		if _, ok := registeredAt(); ok {
			item := map[string]any{"name": city, "running": true}
			if msg := loadError(); msg != "" {
				item["running"] = false
				item["error"] = msg
			}
			items = append(items, item)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": len(items)})
	})
	mux.HandleFunc("GET /v0/city/{name}/health", func(w http.ResponseWriter, r *http.Request) {
		at, ok := registeredAt()
		if !ok || r.PathValue("name") != city || loadError() != "" || time.Since(at) < time.Duration(envInt("FAKE_GC_OPEN_MS"))*time.Millisecond {
			http.Error(w, `{"title":"Not Found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "version": version, "city": city})
	})
	go func() { _ = http.Serve(ln, mux) }()

	if ms := envInt("FAKE_GC_EXIT_MS"); ms > 0 && runs <= envInt("FAKE_GC_EXIT_RUNS") {
		time.AfterFunc(time.Duration(ms)*time.Millisecond, func() { os.Exit(3) })
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM)
	for range sig {
		if os.Getenv("FAKE_GC_IGNORE_TERM") == "1" {
			continue
		}
		_ = os.WriteFile(filepath.Join(dir, "term"), []byte("1"), 0o644)
		ln.Close()
		time.Sleep(time.Duration(envInt("FAKE_GC_STOP_MS")) * time.Millisecond)
		return 0
	}
	return 0
}

// freeAddr returns a loopback address that was free a moment ago.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// fakeEnv points the agent's children at the fake, and returns the directory
// of its witnesses.
func fakeEnv(t *testing.T, addr, city string, extra map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FAKE_GC", "1")
	t.Setenv("FAKE_GC_DIR", dir)
	t.Setenv("FAKE_GC_ADDR", addr)
	t.Setenv("FAKE_GC_CITY", city)
	for k, v := range extra {
		t.Setenv(k, v)
	}
	return dir
}

func readFile(dir, name string) string {
	b, _ := os.ReadFile(filepath.Join(dir, name))
	return string(b)
}

func countLines(dir, name, prefix string) int {
	n := 0
	for _, l := range strings.Split(readFile(dir, name), "\n") {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func eventually(t *testing.T, what string, within time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", within, what)
}
