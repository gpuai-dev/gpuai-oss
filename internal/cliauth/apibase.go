package cliauth

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
)

// AllowInsecureHTTPEnv lets the CLI send its API key over plain http to a
// server that is not on this machine. Off unless set to a true value.
const AllowInsecureHTTPEnv = "GPUAI_ALLOW_INSECURE_HTTP"

// ErrKeyWithoutBase is returned when the API key comes from the environment
// and nothing says which server it is for.
var ErrKeyWithoutBase = errors.New("GPUAI_API_KEY is set but no API base was chosen")

// CheckAPIBase decides whether the CLI may send its API key to base.
//
// The key is a bearer token, so where it goes matters:
//
//   - https is always fine.
//   - Plain http is fine to this machine (localhost or a loopback address),
//     which is how a local gpuctl is reached. To any other host it would put
//     the key on the network in the clear, so it is refused unless
//     GPUAI_ALLOW_INSECURE_HTTP is set.
//   - A key taken from the GPUAI_API_KEY environment variable is not sent to
//     the built-in default address. That variable is also what other GPU.ai
//     tools read, so a key left in the shell for another service would
//     otherwise go to whatever listens on the default local port. Naming the
//     server (--api-base, GPUAI_API_BASE, or `gpu login`) lifts this.
//
// tokenSource and baseSource are the sources reported by ResolveToken and
// ResolveAPIBase ("flag" when --api-base was given).
func CheckAPIBase(base, tokenSource, baseSource string) error {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return fmt.Errorf("API base %q is not a URL: expect something like https://gpu.example.com/v1", base)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) && !allowInsecureHTTP() {
			return fmt.Errorf("API base %q is plain http to another machine, which would send the API key over the network unencrypted: "+
				"use an https URL, or set %s=1 if this network is trusted", base, AllowInsecureHTTPEnv)
		}
	default:
		return fmt.Errorf("API base %q must be an http or https URL", base)
	}
	if tokenSource == "env" && baseSource == "default" {
		return fmt.Errorf("%w: set GPUAI_API_BASE to the server this key is for (a local gpuctl is %s), pass --api-base, or run `gpu login`. "+
			"The key is not sent to the default address on its own, in case it belongs to another service", ErrKeyWithoutBase, DefaultAPIBase)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func allowInsecureHTTP() bool {
	v, err := strconv.ParseBool(os.Getenv(AllowInsecureHTTPEnv))
	return err == nil && v
}
