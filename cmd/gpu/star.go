package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/gpuai-dev/gpuai-oss/internal/cliauth"
	"github.com/gpuai-dev/gpuai-oss/internal/cliprint"
)

// starRepoURL is the open-source repository the hint and `gpu star` point at.
const starRepoURL = "https://github.com/gpuai-dev/gpuai-oss"

// starRepoSlug is the same repository as owner/name, the form the GitHub API
// and the success line use.
const starRepoSlug = "gpuai-dev/gpuai-oss"

// starHintLine is the one line printed to stderr after a launch that reached
// its ready state. It only names the command: the hint never stars anything.
const starHintLine = `Saved you time? Star us: run "gpu star" or visit ` + starRepoURL

// starOptOutEnv turns the hint off for good when set to any non-empty value.
const starOptOutEnv = "GPUAI_NO_STAR_PROMPT"

// starReminderLaunch is the successful launch on which the hint is shown a
// second and last time.
const starReminderLaunch = 10

// starState is the on-disk record that keeps the hint from nagging. It lives
// next to credentials.json, in the same directory and with the same mode.
type starState struct {
	// Launches counts successful launches seen in an interactive session.
	Launches int `json:"launches"`
	// Shown counts how many times the hint has been printed (at most 2).
	Shown int `json:"shown"`
	// Done is set by `gpu star`; the hint is never shown again after it.
	Done bool `json:"done"`
}

// starContext is everything about the current invocation that decides whether
// the hint may be shown at all.
type starContext struct {
	StderrTTY bool   // stderr is a terminal a person is reading
	Output    string // resolved --output value
	CI        bool   // the CI environment variable is set
	OptOut    bool   // GPUAI_NO_STAR_PROMPT is set
}

// interactive reports whether a person is plausibly reading stderr. Anything
// scripted (piped stderr, JSON output, CI, the opt-out) is not interactive.
func (c starContext) interactive() bool {
	return c.StderrTTY && c.Output == cliprint.FormatTable && !c.CI && !c.OptOut
}

// decideStarHint is the whole policy: given the invocation and the stored
// state, it returns the state to store and whether to print the hint.
//
// The hint is shown on the first successful interactive launch, once more on
// the starReminderLaunch-th, and never after that or after `gpu star`. save
// is false when nothing changed, so a settled machine does no writes.
func decideStarHint(c starContext, st starState) (next starState, show, save bool) {
	if !c.interactive() || st.Done || st.Shown >= 2 {
		return st, false, false
	}
	next = st
	next.Launches++
	switch {
	case next.Shown == 0:
		show = true
	case next.Launches >= starReminderLaunch:
		show = true
	}
	if show {
		next.Shown++
	}
	return next, show, true
}

// starStatePath returns the state file path, beside credentials.json so it
// honors XDG_CONFIG_HOME the same way.
func starStatePath() string {
	return filepath.Join(filepath.Dir(cliauth.CredentialsPath()), "star_prompt.json")
}

// loadStarState reads the state file. A missing file is the zero state; any
// other failure (unreadable, not JSON) is an error so the caller stays quiet.
func loadStarState(path string) (starState, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return starState{}, nil
		}
		return starState{}, err
	}
	var st starState
	if err := json.Unmarshal(b, &st); err != nil {
		return starState{}, err
	}
	return st, nil
}

// saveStarState writes the state file atomically with the modes the CLI uses
// for credentials: directory 0700, file 0600.
func saveStarState(path string, st starState) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".star_prompt-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op once the rename has happened
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := json.NewEncoder(tmp).Encode(st); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// stderrIsTerminal reports whether the process's stderr is a terminal.
// A variable so tests can stand in for a real terminal.
var stderrIsTerminal = func() bool { return term.IsTerminal(int(os.Stderr.Fd())) }

// currentStarContext reads the invocation's environment.
func currentStarContext(output string) starContext {
	return starContext{
		StderrTTY: stderrIsTerminal(),
		Output:    output,
		CI:        os.Getenv("CI") != "",
		OptOut:    os.Getenv(starOptOutEnv) != "",
	}
}

// maybeStarHint prints the star hint to errOut after a successful launch when
// decideStarHint allows it. It never returns an error and never writes to
// stdout. The state is saved BEFORE the line is printed, so a state file that
// cannot be read or written means the hint stays silent rather than repeating
// on every launch.
func maybeStarHint(errOut io.Writer, output string) {
	c := currentStarContext(output)
	if !c.interactive() {
		return // no file I/O at all for scripted runs
	}
	path := starStatePath()
	st, err := loadStarState(path)
	if err != nil {
		return
	}
	next, show, save := decideStarHint(c, st)
	if !save {
		return
	}
	if err := saveStarState(path, next); err != nil {
		return
	}
	if show {
		fmt.Fprintln(errOut, starHintLine)
	}
}

// markStarDone records that the user has run `gpu star`, so the hint is not
// shown again. Best effort: a failure is not the user's problem.
func markStarDone() {
	path := starStatePath()
	st, _ := loadStarState(path) // an unreadable file is replaced
	st.Done = true
	_ = saveStarState(path, st)
}

// ghStarTimeout bounds the one gh call `gpu star` makes. A variable so tests
// can shorten it.
var ghStarTimeout = 10 * time.Second

// errGhNotInstalled is returned by execGhStar when gh is not on PATH.
var errGhNotInstalled = errors.New("gh not found on PATH")

// execGhStar is the injectable "star the repository with the GitHub CLI"
// call. It returns gh's combined output and its error. Tests override it so
// they never run the real gh or reach the network.
//
// Starring changes the user's GitHub account, so this is called from exactly
// one place: the RunE of `gpu star`, which the user ran on purpose.
var execGhStar = ghStarImpl

// ghStarImpl runs `gh api -X PUT /user/starred/<repo>`. The binary is executed
// directly with an argument list (no shell) and inherits the environment, so
// gh uses its own stored login. The CLI never reads or prints a token.
func ghStarImpl(ctx context.Context) (string, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return "", errGhNotInstalled
	}
	c := exec.CommandContext(ctx, gh, "api", "-X", "PUT", "/user/starred/"+starRepoSlug)
	c.WaitDelay = time.Second // do not hang on a child that ignores the kill
	out, err := c.CombinedOutput()
	return string(out), err
}

// ghStarFailure turns a failed gh call into one plain sentence for stderr.
// gh's own output is only inspected, never echoed.
func ghStarFailure(ctx context.Context, out string, err error) string {
	var exit *exec.ExitError
	switch {
	case errors.Is(err, errGhNotInstalled):
		return "the GitHub CLI (gh) is not installed. Star it on the page."
	case ctx.Err() != nil:
		return fmt.Sprintf("gh did not answer within %s. Star it on the page.", ghStarTimeout)
	// gh exits 4 when it needs a login, and a stale login is an HTTP 401.
	case errors.As(err, &exit) && exit.ExitCode() == 4,
		strings.Contains(out, "gh auth login"), strings.Contains(out, "HTTP 401"):
		return "gh is not signed in. Run gh auth login, or star it on the page."
	default:
		return "the gh request failed. Star it on the page."
	}
}

// newStarCmd builds `gpu star`. With the GitHub CLI installed and signed in it
// stars the repository under the user's own login; otherwise it opens the
// repository page, where the user clicks Star.
func newStarCmd() *cobra.Command {
	var printOnly, browserOnly bool
	cmd := &cobra.Command{
		Use:   "star",
		Short: "Star the GPU.ai open-source repository on GitHub, or open its page",
		Long: "Stars " + starRepoURL + " from the terminal when it can. If the GitHub CLI " +
			"(gh) is installed and signed in, this runs gh api -X PUT /user/starred/" + starRepoSlug +
			", which stars the repository with your own gh login. The CLI never sees your GitHub " +
			"token. If gh is missing, not signed in, or the call fails, the command opens the " +
			"repository page in your default browser instead, says why on stderr, and still exits " +
			"0. You click Star on the page. The URL is always printed, so it also works over SSH " +
			"or on a machine with no browser. Starring only happens when you run this command. " +
			"Nothing else in the CLI calls gh. Use --browser to skip gh and open the page, or " +
			"--print to only print the URL. Running this command also turns off the one-line star " +
			"hint that follows a successful launch. To turn the hint off without running it, set " +
			starOptOutEnv + "=1.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			markStarDone()
			if printOnly {
				fmt.Fprintln(out, starRepoURL)
				return nil
			}
			if !browserOnly {
				ctx, cancel := context.WithTimeout(cmd.Context(), ghStarTimeout)
				ghOut, err := execGhStar(ctx)
				why := ""
				if err != nil {
					why = ghStarFailure(ctx, ghOut, err)
				}
				cancel()
				if err == nil {
					fmt.Fprintf(out, "Starred %s. Thank you.\n%s\n", starRepoSlug, starRepoURL)
					return nil
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "Could not star from the terminal: %s\n", why)
			}
			fmt.Fprintln(out, starRepoURL)
			if os.Getenv("GPU_BROWSER_DISABLED") != "" || os.Getenv("GPUCTL_BROWSER_DISABLED") != "" {
				return nil
			}
			if err := execOpenBrowser(starRepoURL); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "(couldn't launch a browser: %v. Open the URL above manually.)\n", err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&printOnly, "print", false, "Only print the URL: no gh call, no browser")
	cmd.Flags().BoolVar(&browserOnly, "browser", false, "Skip gh and open the repository page in a browser")
	return cmd
}
