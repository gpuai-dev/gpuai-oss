package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// No test in this package may run the real gh: that would star the repository
// from the account of whoever runs the tests. Tests that exercise `gpu star`
// install their own stand-in with stubGh.
func init() {
	execGhStar = func(context.Context) (string, error) { return "", errGhNotInstalled }
}

// interactiveCtx is an invocation where the hint is allowed.
var interactiveCtx = starContext{StderrTTY: true, Output: "table"}

func TestDecideStarHint_FirstSecondAndTenthLaunch(t *testing.T) {
	st := starState{}
	var shownOn []int
	for launch := 1; launch <= 25; launch++ {
		next, show, save := decideStarHint(interactiveCtx, st)
		if show {
			shownOn = append(shownOn, launch)
			if !save {
				t.Fatalf("launch %d: shown without saving, so it would repeat", launch)
			}
		}
		st = next
	}
	if len(shownOn) != 2 || shownOn[0] != 1 || shownOn[1] != starReminderLaunch {
		t.Fatalf("hint shown on launches %v, want [1 %d]", shownOn, starReminderLaunch)
	}
	// Settled: nothing more to record, so no more writes.
	if _, show, save := decideStarHint(interactiveCtx, st); show || save {
		t.Errorf("after the reminder: show=%v save=%v, want both false", show, save)
	}
}

func TestDecideStarHint_NeverWhenNotInteractive(t *testing.T) {
	cases := map[string]starContext{
		"stderr not a TTY": {StderrTTY: false, Output: "table"},
		"json output":      {StderrTTY: true, Output: "json"},
		"unknown output":   {StderrTTY: true, Output: "yaml"},
		"CI":               {StderrTTY: true, Output: "table", CI: true},
		"opt-out env":      {StderrTTY: true, Output: "table", OptOut: true},
	}
	for name, c := range cases {
		// Both a fresh machine and one that is due its reminder.
		for _, st := range []starState{{}, {Launches: starReminderLaunch - 1, Shown: 1}} {
			next, show, save := decideStarHint(c, st)
			if show || save || next != st {
				t.Errorf("%s (state %+v): show=%v save=%v next=%+v, want no hint and no state change", name, st, show, save, next)
			}
		}
	}
}

func TestDecideStarHint_NeverAfterStarCommand(t *testing.T) {
	for _, st := range []starState{{Done: true}, {Launches: starReminderLaunch - 1, Shown: 1, Done: true}} {
		if _, show, save := decideStarHint(interactiveCtx, st); show || save {
			t.Errorf("state %+v: show=%v save=%v, want both false", st, show, save)
		}
	}
}

// starTestEnv makes the process look interactive and points the state file at
// a fresh directory. It returns that directory. It also replaces the gh call
// with one that fails the test, so no test can reach the real gh, and any code
// path that calls gh without the test asking for it (stubGh) is caught.
func starTestEnv(t *testing.T) string {
	t.Helper()
	oldGh := execGhStar
	execGhStar = func(context.Context) (string, error) {
		t.Error("gh was called on a path that must never star anything")
		return "", errGhNotInstalled
	}
	t.Cleanup(func() { execGhStar = oldGh })
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv(starOptOutEnv, "")
	t.Setenv("CI", "")
	old := stderrIsTerminal
	stderrIsTerminal = func() bool { return true }
	t.Cleanup(func() { stderrIsTerminal = old })
	return dir
}

func TestMaybeStarHint_OncePerMachineThenReminder(t *testing.T) {
	dir := starTestEnv(t)
	var got []int
	for launch := 1; launch <= 12; launch++ {
		buf := &bytes.Buffer{}
		maybeStarHint(buf, "table")
		switch buf.String() {
		case "":
		case starHintLine + "\n":
			got = append(got, launch)
		default:
			t.Fatalf("launch %d: unexpected output %q", launch, buf.String())
		}
	}
	if len(got) != 2 || got[0] != 1 || got[1] != starReminderLaunch {
		t.Fatalf("hint printed on launches %v, want [1 %d]", got, starReminderLaunch)
	}
	path := filepath.Join(dir, "gpu", "star_prompt.json")
	if path != starStatePath() {
		t.Fatalf("state path = %s, want %s", starStatePath(), path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st starState
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatalf("state is not JSON: %v (%s)", err, b)
	}
	if st != (starState{Launches: starReminderLaunch, Shown: 2}) {
		t.Errorf("state = %+v", st)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(path)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("state file mode = %o, want 600", fi.Mode().Perm())
		}
		di, _ := os.Stat(filepath.Dir(path))
		if di.Mode().Perm() != 0o700 {
			t.Errorf("state dir mode = %o, want 700", di.Mode().Perm())
		}
	}
}

func TestMaybeStarHint_ScriptedRunsTouchNothing(t *testing.T) {
	type setup func(t *testing.T) string // returns the --output value
	cases := map[string]setup{
		"stderr not a TTY": func(t *testing.T) string {
			stderrIsTerminal = func() bool { return false }
			return "table"
		},
		"json output": func(t *testing.T) string { return "json" },
		"CI":          func(t *testing.T) string { t.Setenv("CI", "true"); return "table" },
		"opt-out env": func(t *testing.T) string { t.Setenv(starOptOutEnv, "1"); return "table" },
	}
	for name, prep := range cases {
		t.Run(name, func(t *testing.T) {
			dir := starTestEnv(t)
			output := prep(t)
			buf := &bytes.Buffer{}
			maybeStarHint(buf, output)
			if buf.Len() != 0 {
				t.Errorf("printed %q", buf.String())
			}
			if _, err := os.Stat(filepath.Join(dir, "gpu")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("state directory was created for a scripted run (err=%v)", err)
			}
		})
	}
}

func TestMaybeStarHint_UnreadableStateStaysQuiet(t *testing.T) {
	cases := map[string]func(t *testing.T, path string){
		"not JSON": func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		// A directory where the file should be: ReadFile fails with an error
		// that is not "does not exist", whoever runs the test.
		"read error": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, corrupt := range cases {
		t.Run(name, func(t *testing.T) {
			dir := starTestEnv(t)
			if err := os.MkdirAll(filepath.Join(dir, "gpu"), 0o700); err != nil {
				t.Fatal(err)
			}
			corrupt(t, starStatePath())
			for i := 0; i < 3; i++ {
				buf := &bytes.Buffer{}
				maybeStarHint(buf, "table")
				if buf.Len() != 0 {
					t.Fatalf("call %d printed %q with unreadable state", i+1, buf.String())
				}
			}
		})
	}
}

// With nowhere to record that the hint was shown, it must not be shown: the
// alternative is the same line after every launch.
func TestMaybeStarHint_UnwritableStateStaysQuiet(t *testing.T) {
	dir := starTestEnv(t)
	// The config "directory" is a regular file, so MkdirAll fails for any
	// user, root included.
	if err := os.WriteFile(filepath.Join(dir, "gpu"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		buf := &bytes.Buffer{}
		maybeStarHint(buf, "table")
		if buf.Len() != 0 {
			t.Fatalf("call %d printed %q with unwritable state", i+1, buf.String())
		}
	}
}

// fakeLaunchAPI serves the three calls a waited `instances create` makes. The
// operation ends in finalState.
func fakeLaunchAPI(t *testing.T, finalState string) *httptest.Server {
	t.Helper()
	const resourceID = "gpu-star-1"
	mux := http.NewServeMux()
	mux.HandleFunc("/instances", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Operation-Id", "op-star-1")
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"operation_id": "op-star-1", "kind": "instance.create", "state": "pending",
			"created_at": "2026-05-14T00:00:00Z", "updated_at": "2026-05-14T00:00:00Z",
		})
	})
	// No priced rows: the launch can only land on free capacity, so the CLI
	// does not stop to ask about billing.
	mux.HandleFunc("/pricing", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}, "next_cursor": nil})
	})
	mux.HandleFunc("/operations/op-star-1", func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{
			"operation_id": "op-star-1", "kind": "instance.create", "state": finalState,
			"created_at": "2026-05-14T00:00:00Z", "updated_at": "2026-05-14T00:00:05Z",
		}
		switch finalState {
		case "succeeded":
			body["resource_id"] = resourceID
		case "failed":
			body["error"] = map[string]any{"code": "operation_failed", "detail": "no capacity"}
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	mux.HandleFunc("/instances/"+resourceID, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": resourceID, "status": "running", "gpu_type": "h100_sxm",
			"gpu_count": 1, "tier": "on_demand", "region": "us-east",
			"price_per_hour": 2.5, "created_at": "2026-05-14T00:00:00Z",
		})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("GPUAI_API_KEY", "gpuai_live_test")
	t.Setenv("GPUAI_API_BASE", srv.URL)
	return srv
}

// runStarCreate runs `gpu instances create` with extra args and returns stdout,
// stderr, and the command error.
func runStarCreate(extra ...string) (string, string, error) {
	root := newRootCmd()
	root.SetArgs(append([]string{"instances", "create", "-t", "h100_sxm", "--max-price", "3"}, extra...))
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	root.SetOut(stdout)
	root.SetErr(stderr)
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

// The hint goes to stderr only, and stdout is byte-for-byte what it is with
// the hint off, in both output formats.
func TestInstancesCreate_StarHintLeavesStdoutUnchanged(t *testing.T) {
	for _, format := range []string{"json", "table"} {
		t.Run(format, func(t *testing.T) {
			fakeLaunchAPI(t, "succeeded")

			// Baseline: the hint is off.
			starTestEnv(t)
			t.Setenv(starOptOutEnv, "1")
			baseOut, baseErr, err := runStarCreate("--output", format)
			if err != nil {
				t.Fatalf("baseline: %v", err)
			}

			// Same launch on a fresh, interactive machine.
			starTestEnv(t)
			gotOut, gotErr, err := runStarCreate("--output", format)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if gotOut != baseOut {
				t.Errorf("stdout changed.\nwith hint off:\n%s\nwith hint on:\n%s", baseOut, gotOut)
			}
			if strings.Contains(gotOut, "Star us") {
				t.Errorf("hint leaked to stdout: %s", gotOut)
			}
			wantErr := baseErr
			if format == "table" {
				wantErr += starHintLine + "\n"
			}
			if gotErr != wantErr {
				t.Errorf("stderr = %q\nwant     %q", gotErr, wantErr)
			}
			if format == "json" {
				var v map[string]any
				if err := json.Unmarshal([]byte(gotOut), &v); err != nil {
					t.Errorf("stdout is not a single JSON document: %v\n%s", err, gotOut)
				}
			}
		})
	}
}

func TestInstancesCreate_StarHintOnlyOnce(t *testing.T) {
	fakeLaunchAPI(t, "succeeded")
	starTestEnv(t)
	for i, want := range []int{1, 0, 0} {
		_, stderr, err := runStarCreate("--output", "table")
		if err != nil {
			t.Fatalf("launch %d: %v", i+1, err)
		}
		if n := strings.Count(stderr, starHintLine); n != want {
			t.Errorf("launch %d: hint printed %d times, want %d", i+1, n, want)
		}
	}
}

// No hint unless the CLI saw the launch succeed: not when the operation
// failed, not when the wait ran out, not when it never waited.
func TestInstancesCreate_NoStarHintWithoutObservedSuccess(t *testing.T) {
	cases := []struct {
		name       string
		finalState string
		args       []string
		wantErr    bool
	}{
		{"operation failed", "failed", nil, true},
		{"operation cancelled", "cancelled", nil, true},
		{"wait timed out", "pending", []string{"--wait-timeout", "1ns"}, true},
		{"did not wait", "succeeded", []string{"--wait-timeout", "0"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fakeLaunchAPI(t, tc.finalState)
			dir := starTestEnv(t)
			stdout, stderr, err := runStarCreate(append([]string{"--output", "table"}, tc.args...)...)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if strings.Contains(stdout+stderr, "Star us") {
				t.Errorf("hint printed.\nstdout: %s\nstderr: %s", stdout, stderr)
			}
			if _, err := os.Stat(filepath.Join(dir, "gpu", "star_prompt.json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a launch that did not succeed was counted (err=%v)", err)
			}
		})
	}
}

// stubBrowser replaces the browser opener and records the URLs it is given.
func stubBrowser(t *testing.T, fail error) *[]string {
	t.Helper()
	var opened []string
	old := execOpenBrowser
	execOpenBrowser = func(url string) error {
		opened = append(opened, url)
		return fail
	}
	t.Cleanup(func() { execOpenBrowser = old })
	t.Setenv("GPU_BROWSER_DISABLED", "")
	t.Setenv("GPUCTL_BROWSER_DISABLED", "")
	return &opened
}

func runStar(args ...string) (string, string, error) {
	root := newRootCmd()
	root.SetArgs(append([]string{"star"}, args...))
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	root.SetOut(stdout)
	root.SetErr(stderr)
	err := root.Execute()
	return stdout.String(), stderr.String(), err
}

// stubGh replaces the gh call with one that returns out and err, and counts
// how often it is called. Call it after starTestEnv.
func stubGh(t *testing.T, out string, err error) *int {
	t.Helper()
	calls := 0
	old := execGhStar
	execGhStar = func(context.Context) (string, error) {
		calls++
		return out, err
	}
	t.Cleanup(func() { execGhStar = old })
	return &calls
}

// ghExitError is a real *exec.ExitError with the given exit code, the error
// gh's own failures come back as.
func ghExitError(t *testing.T, code string) error {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	err := exec.Command("sh", "-c", "exit "+code).Run()
	if err == nil {
		t.Fatal("expected an exit error")
	}
	return err
}

func assertStarDone(t *testing.T) {
	t.Helper()
	st, err := loadStarState(starStatePath())
	if err != nil || !st.Done {
		t.Fatalf("state = %+v, err = %v; want done", st, err)
	}
	// The hint is off from here on, including on a first launch.
	buf := &bytes.Buffer{}
	maybeStarHint(buf, "table")
	if buf.Len() != 0 {
		t.Errorf("hint printed after `gpu star`: %q", buf.String())
	}
}

const starFallbackPrefix = "Could not star from the terminal: "

// gh is installed and signed in: the repository is starred from the terminal,
// no browser opens, and the hint ends. No GPU.ai login is needed.
func TestStarCmd_GhSucceeds(t *testing.T) {
	starTestEnv(t)
	t.Setenv("GPUAI_API_KEY", "") // not logged in
	opened := stubBrowser(t, nil)
	calls := stubGh(t, "", nil)

	stdout, stderr, err := runStar()
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if want := "Starred gpuai-dev/gpuai-oss. Thank you.\n" + starRepoURL + "\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if *calls != 1 {
		t.Errorf("gh called %d times, want 1", *calls)
	}
	if len(*opened) != 0 {
		t.Errorf("browser opened after a successful star: %v", *opened)
	}
	assertStarDone(t)
}

// Every way gh can fail ends the same: today's behaviour (URL on stdout, the
// page in the browser), one plain line on stderr, exit 0, hint off.
func TestStarCmd_GhFailureFallsBackToBrowser(t *testing.T) {
	cases := []struct {
		name string
		out  string
		err  func(t *testing.T) error
		want string
	}{
		{"gh missing", "", func(*testing.T) error { return errGhNotInstalled },
			"the GitHub CLI (gh) is not installed. Star it on the page."},
		{"not signed in (exit 4)", "", func(t *testing.T) error { return ghExitError(t, "4") },
			"gh is not signed in. Run gh auth login, or star it on the page."},
		{"not signed in (message)", "To get started with GitHub CLI, please run:  gh auth login\n",
			func(t *testing.T) error { return ghExitError(t, "1") },
			"gh is not signed in. Run gh auth login, or star it on the page."},
		{"stale login", "gh: Bad credentials (HTTP 401)\n", func(t *testing.T) error { return ghExitError(t, "1") },
			"gh is not signed in. Run gh auth login, or star it on the page."},
		{"other failure", "gh: Not Found (HTTP 404)\nsecret-looking-output\n",
			func(t *testing.T) error { return ghExitError(t, "1") },
			"the gh request failed. Star it on the page."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			starTestEnv(t)
			opened := stubBrowser(t, nil)
			calls := stubGh(t, tc.out, tc.err(t))

			stdout, stderr, err := runStar()
			if err != nil {
				t.Fatalf("a gh failure must not fail the command: %v", err)
			}
			if stdout != starRepoURL+"\n" {
				t.Errorf("stdout = %q, want the URL on its own line", stdout)
			}
			if want := starFallbackPrefix + tc.want + "\n"; stderr != want {
				t.Errorf("stderr = %q\nwant     %q", stderr, want)
			}
			if *calls != 1 {
				t.Errorf("gh called %d times, want 1", *calls)
			}
			if len(*opened) != 1 || (*opened)[0] != starRepoURL {
				t.Errorf("browser opened %v, want [%s]", *opened, starRepoURL)
			}
			assertStarDone(t)
		})
	}
}

// A gh that hangs is cut off by the timeout and treated like any failure.
func TestStarCmd_GhTimeoutFallsBackToBrowser(t *testing.T) {
	starTestEnv(t)
	opened := stubBrowser(t, nil)
	oldTimeout := ghStarTimeout
	ghStarTimeout = 20 * time.Millisecond
	t.Cleanup(func() { ghStarTimeout = oldTimeout })
	oldGh := execGhStar
	execGhStar = func(ctx context.Context) (string, error) {
		select {
		case <-ctx.Done(): // what exec.CommandContext does: killed at the deadline
			return "", ctx.Err()
		case <-time.After(30 * time.Second):
			return "", nil
		}
	}
	t.Cleanup(func() { execGhStar = oldGh })

	start := time.Now()
	stdout, stderr, err := runStar()
	if err != nil {
		t.Fatalf("a gh timeout must not fail the command: %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("command took %s, the timeout did not apply", took)
	}
	if stdout != starRepoURL+"\n" {
		t.Errorf("stdout = %q", stdout)
	}
	if want := starFallbackPrefix + "gh did not answer within 20ms. Star it on the page.\n"; stderr != want {
		t.Errorf("stderr = %q\nwant     %q", stderr, want)
	}
	if len(*opened) != 1 {
		t.Errorf("browser opened %v, want once", *opened)
	}
	assertStarDone(t)
}

func TestGhStarTimeoutIsShort(t *testing.T) {
	if ghStarTimeout != 10*time.Second {
		t.Errorf("ghStarTimeout = %s, want 10s", ghStarTimeout)
	}
}

func TestStarCmd_BrowserFailureStillPrintsURL(t *testing.T) {
	starTestEnv(t)
	stubBrowser(t, errors.New("no display"))
	stubGh(t, "", errGhNotInstalled)
	stdout, stderr, err := runStar()
	if err != nil {
		t.Fatalf("a missing browser must not fail the command: %v", err)
	}
	if stdout != starRepoURL+"\n" {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(stderr, "no display") {
		t.Errorf("stderr should say why the browser did not open: %q", stderr)
	}
	if st, _ := loadStarState(starStatePath()); !st.Done {
		t.Error("state not marked done")
	}
}

// --print only prints the URL: no gh call (starTestEnv fails the test on one)
// and no browser.
func TestStarCmd_PrintOnlyPrintsURL(t *testing.T) {
	for _, args := range [][]string{{"--print"}, {"--print", "--browser"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			starTestEnv(t)
			opened := stubBrowser(t, nil)
			stdout, stderr, err := runStar(args...)
			if err != nil || stdout != starRepoURL+"\n" || stderr != "" {
				t.Fatalf("stdout = %q, stderr = %q, err = %v", stdout, stderr, err)
			}
			if len(*opened) != 0 {
				t.Errorf("browser opened with --print: %v", *opened)
			}
			assertStarDone(t)
		})
	}
}

// --browser skips gh (starTestEnv fails the test on a gh call) and behaves as
// the command did before it could star.
func TestStarCmd_BrowserFlagSkipsGh(t *testing.T) {
	starTestEnv(t)
	opened := stubBrowser(t, nil)
	stdout, stderr, err := runStar("--browser")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if stdout != starRepoURL+"\n" {
		t.Errorf("stdout = %q, want the URL on its own line", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
	if len(*opened) != 1 || (*opened)[0] != starRepoURL {
		t.Errorf("browser opened %v, want [%s]", *opened, starRepoURL)
	}
	assertStarDone(t)
}

// The browser-disabled variables only stop the browser. gh is still tried,
// and the fallback still prints the URL.
func TestStarCmd_BrowserDisabledEnv(t *testing.T) {
	for _, env := range []string{"GPU_BROWSER_DISABLED", "GPUCTL_BROWSER_DISABLED"} {
		t.Run(env+"/gh fails", func(t *testing.T) {
			starTestEnv(t)
			opened := stubBrowser(t, nil)
			calls := stubGh(t, "", errGhNotInstalled)
			t.Setenv(env, "1")
			stdout, stderr, err := runStar()
			if err != nil || stdout != starRepoURL+"\n" {
				t.Fatalf("stdout = %q, err = %v", stdout, err)
			}
			if !strings.HasPrefix(stderr, starFallbackPrefix) {
				t.Errorf("stderr = %q", stderr)
			}
			if *calls != 1 || len(*opened) != 0 {
				t.Errorf("gh calls = %d (want 1), browser opened %v (want none)", *calls, *opened)
			}
			assertStarDone(t)
		})
		t.Run(env+"/gh succeeds", func(t *testing.T) {
			starTestEnv(t)
			opened := stubBrowser(t, nil)
			calls := stubGh(t, "", nil)
			t.Setenv(env, "1")
			stdout, _, err := runStar()
			if err != nil || !strings.HasPrefix(stdout, "Starred ") {
				t.Fatalf("stdout = %q, err = %v", stdout, err)
			}
			if *calls != 1 || len(*opened) != 0 {
				t.Errorf("gh calls = %d (want 1), browser opened %v (want none)", *calls, *opened)
			}
		})
		t.Run(env+"/--browser", func(t *testing.T) {
			starTestEnv(t)
			opened := stubBrowser(t, nil)
			t.Setenv(env, "1")
			stdout, _, err := runStar("--browser")
			if err != nil || stdout != starRepoURL+"\n" {
				t.Fatalf("stdout = %q, err = %v", stdout, err)
			}
			if len(*opened) != 0 {
				t.Errorf("browser opened with %s set: %v", env, *opened)
			}
		})
	}
}

// The state file cannot be written: the command still prints the URL and
// opens the page.
func TestStarCmd_UnwritableStateDoesNotFail(t *testing.T) {
	dir := starTestEnv(t)
	if err := os.WriteFile(filepath.Join(dir, "gpu"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	opened := stubBrowser(t, nil)
	stubGh(t, "", errGhNotInstalled)
	stdout, _, err := runStar()
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if stdout != starRepoURL+"\n" || len(*opened) != 1 {
		t.Errorf("stdout = %q, opened = %v", stdout, *opened)
	}
}

// Starring acts on the user's GitHub account, so it happens only when the user
// runs `gpu star`. The post-launch hint, on the launches where it is printed
// and on the ones where it is not, must never call gh.
func TestStarHint_NeverCallsGh(t *testing.T) {
	fakeLaunchAPI(t, "succeeded")
	starTestEnv(t)
	calls := stubGh(t, "", nil)

	hints := 0
	for launch := 1; launch <= starReminderLaunch+1; launch++ {
		_, stderr, err := runStarCreate("--output", "table")
		if err != nil {
			t.Fatalf("launch %d: %v", launch, err)
		}
		hints += strings.Count(stderr, starHintLine)
	}
	for i := 0; i < 3; i++ {
		maybeStarHint(&bytes.Buffer{}, "table")
	}
	if hints != 2 {
		t.Fatalf("hint printed %d times, want 2 (the test must cover launches that show it)", hints)
	}
	if *calls != 0 {
		t.Errorf("gh was called %d times by the post-launch hint, want 0", *calls)
	}
}

// The real gh call, against a fake gh on PATH: the binary is executed directly
// with the exact argument list, and the user's environment is inherited.
func TestGhStarImpl_ArgsAndEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake gh is a shell script")
	}
	dir := t.TempDir()
	record := filepath.Join(dir, "record")
	script := "#!/bin/sh\nfor a in \"$@\"; do echo \"arg:$a\" >> \"$GH_FAKE_RECORD\"; done\n" +
		"echo \"env:$GH_FAKE_MARK\" >> \"$GH_FAKE_RECORD\"\necho fake-output\nexit \"$GH_FAKE_EXIT\"\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir) // only the fake: the real gh cannot be found
	t.Setenv("GH_FAKE_RECORD", record)
	t.Setenv("GH_FAKE_MARK", "inherited")

	t.Setenv("GH_FAKE_EXIT", "0")
	out, err := ghStarImpl(context.Background())
	if err != nil || out != "fake-output\n" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	b, _ := os.ReadFile(record)
	want := "arg:api\narg:-X\narg:PUT\narg:/user/starred/gpuai-dev/gpuai-oss\nenv:inherited\n"
	if string(b) != want {
		t.Errorf("gh was run with\n%s\nwant\n%s", b, want)
	}

	t.Setenv("GH_FAKE_EXIT", "4")
	out, err = ghStarImpl(context.Background())
	if got := ghStarFailure(context.Background(), out, err); !strings.Contains(got, "not signed in") {
		t.Errorf("exit 4 read as %q (err = %v)", got, err)
	}

	t.Setenv("PATH", t.TempDir()) // no gh at all
	if _, err := ghStarImpl(context.Background()); !errors.Is(err, errGhNotInstalled) {
		t.Errorf("err = %v, want errGhNotInstalled", err)
	}
}

// The star repository is named the same way everywhere.
func TestStarRepoSlugMatchesURL(t *testing.T) {
	if starRepoURL != "https://github.com/"+starRepoSlug {
		t.Errorf("starRepoURL %q and starRepoSlug %q disagree", starRepoURL, starRepoSlug)
	}
}

// The copy rules for the user-facing strings: the hint is one line that keeps
// the URL and names the command, there is no em dash or exclamation mark, and
// the help text says both what the command can do: star, or open the page.
func TestStarCopy(t *testing.T) {
	if strings.ContainsAny(starHintLine, "\n—!") {
		t.Errorf("hint line breaks the copy rules: %q", starHintLine)
	}
	if !strings.Contains(starHintLine, starRepoURL) || !strings.Contains(starHintLine, `"gpu star"`) {
		t.Errorf("hint line must keep the URL and name the command: %q", starHintLine)
	}
	cmd := newStarCmd()
	for _, s := range []string{cmd.Short, cmd.Long} {
		if strings.ContainsAny(s, "—!") {
			t.Errorf("help text breaks the copy rules: %q", s)
		}
		low := strings.ToLower(s)
		if !strings.Contains(low, "star") || !strings.Contains(low, "open") {
			t.Errorf("help text must say the command stars or opens the page: %q", s)
		}
	}
	if !strings.Contains(cmd.Long, "gh") || !strings.Contains(cmd.Long, "your own gh login") {
		t.Errorf("long help must say the star uses the user's own gh login: %q", cmd.Long)
	}
}
