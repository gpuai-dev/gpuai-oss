package registrycheck

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// tlsChecker is a production-shaped checker (https, redirects checked) whose
// client trusts one TLS test server.
func tlsChecker(srv *httptest.Server) *Checker {
	client := srv.Client()
	client.CheckRedirect = refuseInsecureRedirect
	return &Checker{scheme: "https", hostmap: func(r string) string { return r }, client: client}
}

// A registry names the token service the pre-flight then sends the stored
// password to. It must not be able to name a plain-http one.
func TestAuthHeader_CredentialsNeverGoToAPlainHTTPRealm(t *testing.T) {
	var mu sync.Mutex
	var leaked []string
	record := func(r *http.Request) {
		if a := r.Header.Get("Authorization"); a != "" {
			mu.Lock()
			leaked = append(leaked, r.URL.Path+" "+a)
			mu.Unlock()
		}
	}
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Write([]byte(`{"token":"t"}`))
	}))
	defer plain.Close()

	for _, realm := range []string{
		plain.URL + "/token",
		"http://token.example.com/token",
		"//token.example.com/token",
		"/token",
		"ftp://token.example.com/token",
		"https://user:pass@token.example.com/token",
		"not a url",
		"",
	} {
		t.Run(realm, func(t *testing.T) {
			registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				record(r)
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+realm+`",service="registry.example.com"`)
				w.WriteHeader(http.StatusUnauthorized)
			}))
			defer registry.Close()
			c := tlsChecker(registry)
			_, err := c.authHeader(context.Background(), registry.URL, "acme/app", &Credentials{Username: "bot", Password: "s3cret"})
			if realm == "" {
				// No realm at all is a Basic-only registry: the credentials go
				// to the registry itself, over https, and nowhere else.
				if err != nil {
					t.Fatalf("basic-only registry: %v", err)
				}
				return
			}
			if !errors.Is(err, ErrUnreachable) {
				t.Fatalf("err = %v, want ErrUnreachable for an unusable token service", err)
			}
		})
	}
	mu.Lock()
	defer mu.Unlock()
	if len(leaked) != 0 {
		t.Errorf("credentials were sent where they must not go: %v", leaked)
	}
}

// A redirect that leaves https is refused, so a request carrying credentials
// is never replayed over plain http.
func TestAuthHeader_RefusesRedirectToPlainHTTP(t *testing.T) {
	var sawPlain bool
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawPlain = true
		w.Write([]byte(`{"token":"t"}`))
	}))
	defer plain.Close()

	var registry *httptest.Server
	registry = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+registry.URL+`/token",service="registry.example.com"`)
			w.WriteHeader(http.StatusUnauthorized)
		case "/token":
			http.Redirect(w, r, plain.URL+"/token", http.StatusFound)
		}
	}))
	defer registry.Close()

	c := tlsChecker(registry)
	_, err := c.authHeader(context.Background(), registry.URL, "acme/app", &Credentials{Username: "bot", Password: "s3cret"})
	if !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
	if sawPlain {
		t.Error("the redirect to plain http was followed")
	}
}

// The token URL is built with proper query encoding: nothing in the service
// name or the repository can add or change a parameter.
func TestTokenURL_EncodesServiceAndScope(t *testing.T) {
	c := &Checker{scheme: "https"}
	got, err := c.tokenURL("https://auth.example.com/token?existing=1", "registry.example.com&scope=repository:other/repo:push", "acme/app")
	if err != nil {
		t.Fatalf("tokenURL: %v", err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse %q: %v", got, err)
	}
	q := u.Query()
	if u.Scheme != "https" || u.Host != "auth.example.com" || u.Path != "/token" {
		t.Errorf("token URL = %q", got)
	}
	if len(q["scope"]) != 1 || q.Get("scope") != "repository:acme/app:pull" {
		t.Errorf("scope = %q, want only the pull scope for the image's own repository", q["scope"])
	}
	if !strings.HasPrefix(q.Get("service"), "registry.example.com&scope=") || q.Get("existing") != "1" {
		t.Errorf("query = %v", q)
	}
}
