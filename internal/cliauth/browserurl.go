package cliauth

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// SafeBrowserURL reports whether raw is safe to hand to the operating
// system's URL opener (open, xdg-open, rundll32). The URLs the CLI opens come
// from API responses, and an opener given something other than a web address
// can do more than open a page: a value starting with "-" is read as an
// option, and a file path or another scheme launches whatever handles it.
// Only an absolute http or https URL with a host, free of whitespace and
// control characters, is accepted.
func SafeBrowserURL(raw string) error {
	if raw == "" {
		return errors.New("empty URL")
	}
	if strings.HasPrefix(raw, "-") {
		return errors.New("URL starts with a dash")
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f {
			return errors.New("URL holds whitespace or a control character")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("URL does not parse")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("URL scheme %q is not http or https", u.Scheme)
	}
	if u.Hostname() == "" {
		return errors.New("URL has no host")
	}
	return nil
}
