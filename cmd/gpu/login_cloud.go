package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/gpuai-dev/gpuai-oss/internal/cliauth"
)

// Defaults for `gpu login --cloud`.
const (
	// defaultCloudEnvFile is the env file deploy/docker-compose.yml passes to
	// gpuctl, relative to a checkout of this repository.
	defaultCloudEnvFile = "deploy/.env"
	// defaultCloudAPIBase is GPU.ai's hosted API, used here only to read the
	// account balance after login.
	defaultCloudAPIBase = "https://api.gpu.ai/v1"
)

// cloudLoginFlags are the flags of `gpu login --cloud`.
type cloudLoginFlags struct {
	enabled   bool
	envFile   string
	loginBase string
	apiBase   string
	noBrowser bool
	// allowFullAccess stores the server's default, unrestricted key when the
	// server cannot issue a restricted one.
	allowFullAccess bool
}

func addCloudLoginFlags(cmd *cobra.Command, f *cloudLoginFlags) {
	cmd.Flags().BoolVar(&f.enabled, "cloud", false,
		"Connect a GPU.ai account as a supplier of real, billed GPUs: sign up or log in from the browser and store the key for gpuctl")
	cmd.Flags().StringVar(&f.envFile, "env-file", defaultCloudEnvFile,
		"With --cloud: the env file your gpuctl reads, where the GPU.ai key is stored as "+cliauth.CloudAPIKeyEnv)
	cmd.Flags().StringVar(&f.loginBase, "login-base", envOr("GPU_LOGIN_BASE", cliauth.DefaultCloudLoginBase),
		"With --cloud: GPU.ai site that serves the browser approval")
	cmd.Flags().StringVar(&f.apiBase, "cloud-api-base", envOr("GPUAI_CLOUD_API_BASE", defaultCloudAPIBase),
		"With --cloud: GPU.ai API base, used to read the account balance")
	cmd.Flags().BoolVar(&f.noBrowser, "no-browser", false,
		"With --cloud: do not open a browser, only print the URL and code")
	cmd.Flags().BoolVar(&f.allowFullAccess, "allow-full-access", false,
		"With --cloud: if GPU.ai cannot issue a key restricted to what gpuctl needs, store an unrestricted key instead of stopping")
}

// Test seams: tests never start a real browser and never wait out a real
// poll interval. cloudLoginSleep nil means the device flow's own timer.
var (
	openBrowserFn   = cliauth.OpenBrowser
	cloudLoginSleep func(context.Context, time.Duration) error
)

// runCloudLogin connects a GPU.ai account to a self-hosted gpuctl.
//
// It runs GPU.ai's device authorization flow, asking for a key restricted to
// cliauth.EngineScopes, and writes the resulting API
// key into the env file gpuctl reads, as GPUAI_CLOUD_API_KEY. That file is where
// every other gpuctl setting already lives and the only configuration gpuctl
// loads, so no new server endpoint or second secret store is needed. The
// key is never printed, and the file is left with mode 0600.
//
// The CLI's own credentials (~/.config/gpu/credentials.json) are for the
// local gpuctl and are not touched.
func runCloudLogin(cmd *cobra.Command, f cloudLoginFlags) error {
	out := cmd.OutOrStdout()
	envFile := f.envFile
	// Check the destination before a key exists. The server shows a key
	// once, so a write that fails after approval would strand it.
	if err := checkEnvFileDestination(envFile, cmd.Flags().Changed("env-file")); err != nil {
		return err
	}

	// Ask for a key that can only do what gpuctl needs. A server that cannot
	// restrict the key is refused unless --allow-full-access says otherwise.
	opts := cliauth.DeviceFlowOpts{
		LoginBaseURL:      f.loginBase,
		Out:               out,
		Sleep:             cloudLoginSleep,
		Scopes:            cliauth.EngineScopes(),
		AllowUnrestricted: f.allowFullAccess,
	}
	if !f.noBrowser && os.Getenv("GPU_BROWSER_DISABLED") == "" {
		opts.OpenBrowser = openBrowserFn
	}
	res, err := cliauth.RunDeviceFlow(cmd.Context(), opts)
	switch {
	case errors.Is(err, cliauth.ErrRestrictedUnsupported):
		return fmt.Errorf("GPU.ai did not offer a key restricted to what gpuctl needs (%s). "+
			"Nothing was approved and no key was created. Either create an API key with only that access in your "+
			"GPU.ai dashboard and set it as %s in %s, or re-run with --allow-full-access to store an unrestricted key "+
			"that carries the full API access of your account role",
			cliauth.DescribeScopes(opts.Scopes), cliauth.CloudAPIKeyEnv, envFile)
	case errors.Is(err, cliauth.ErrRestrictedMismatch):
		return fmt.Errorf("GPU.ai login: %w. Nothing was saved. If a key named \"CLI device flow\" or "+
			"\"CLI device flow (restricted)\" was just created in your GPU.ai dashboard, revoke it", err)
	case err != nil:
		return fmt.Errorf("GPU.ai login: %w", err)
	}

	if err := cliauth.SetEnvFileValue(envFile, cliauth.CloudAPIKeyEnv, res.APIKey); err != nil {
		return fmt.Errorf("the login was approved, but the key could not be saved to %s (%w). "+
			"Revoke the key named \"CLI device flow\" in your GPU.ai dashboard and run this command again", envFile, err)
	}
	suffix := ""
	if res.Last4 != "" {
		suffix = " ending in " + res.Last4
	}
	fmt.Fprintf(out, "\nConnected. The GPU.ai key%s is saved to %s as %s (file mode 0600).\n", suffix, envFile, cliauth.CloudAPIKeyEnv)
	if res.Restricted() {
		fmt.Fprintf(out, "Key access: restricted (%s).\n", cliauth.DescribeScopes(res.Scopes))
	} else {
		fmt.Fprintln(out, "Key access: UNRESTRICTED. GPU.ai issued its default key, which carries the full API access of your\n"+
			"account role. Anyone who can read this file can use that access. Revoke it in your GPU.ai dashboard\n"+
			"(the key is named \"CLI device flow\") when you no longer need it.")
	}

	// The balance is best effort. No amount is promised here: any credit on
	// a new account is granted by GPU.ai, not by this tool.
	balCtx, cancel := context.WithTimeout(cmd.Context(), 15*time.Second)
	defer cancel()
	if cents, berr := cliauth.CloudBalance(balCtx, nil, f.apiBase, res.APIKey); berr == nil {
		fmt.Fprintf(out, "GPU.ai balance: $%.2f\n", float64(cents)/100)
		if cents <= 0 {
			fmt.Fprintln(out, "Add credit in your GPU.ai dashboard before launching. Offerings stay hidden while the balance is empty.")
		}
	}

	fmt.Fprintf(out, "\nRestart gpuctl to load the key:\n\n  docker compose -f deploy/docker-compose.yml up -d\n\n"+
		"GPU.ai offerings then show in `gpu pricing` with BILLED yes. Launching one rents a real GPU\n"+
		"and is charged to your GPU.ai balance until you terminate the instance.\n"+
		"To disconnect, remove the %s line from %s and restart gpuctl.\n", cliauth.CloudAPIKeyEnv, envFile)
	return nil
}

// checkEnvFileDestination verifies the env file can be written before the
// login starts. With the default path it also requires the compose file
// beside it, so the key is not dropped into an unrelated directory.
func checkEnvFileDestination(envFile string, explicit bool) error {
	if envFile == "" {
		return errors.New("--env-file must not be empty")
	}
	dir := filepath.Dir(envFile)
	if !explicit {
		if _, err := os.Stat(filepath.Join(dir, "docker-compose.yml")); err != nil {
			return fmt.Errorf("%s/docker-compose.yml was not found here. Run this from your gpuai-oss checkout, "+
				"or pass --env-file with the env file your gpuctl reads", dir)
		}
	}
	if st, err := os.Stat(envFile); err == nil && st.IsDir() {
		return fmt.Errorf("%s is a directory", envFile)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("directory %s does not exist", dir)
	}
	probe, err := os.CreateTemp(dir, ".env-probe-*.tmp")
	if err != nil {
		return fmt.Errorf("cannot write to %s: %w", dir, err)
	}
	probe.Close()
	return os.Remove(probe.Name())
}
