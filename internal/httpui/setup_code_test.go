package httpui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

// The code is asked unless the connection itself comes from loopback,
// opened by an address or localhost, and not through a proxy.
func TestSetupNeedsCodeUnlessOpenedOnThisMachine(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("::1/128")}
	cases := []struct {
		remote, host string
		header       string
		want         bool
	}{
		{"127.0.0.1:40000", "127.0.0.1:8088", "", false},
		{"127.0.0.1:40000", "localhost:8088", "", false},
		{"127.0.0.1:40000", "LOCALHOST", "", false},
		{"127.0.0.1:40000", "192.0.2.1:8088", "", false},
		{"[::ffff:127.0.0.1]:40000", "localhost", "", false},
		// A name, from loopback too (DNS rebinding in a local browser).
		{"127.0.0.1:40000", "overtide.example.org", "", true},
		{"127.0.0.1:40000", "localhost.example.org", "", true},
		// A reverse proxy on this machine: its clients are anyone.
		{"127.0.0.1:40000", "127.0.0.1:8088", "X-Forwarded-For", true},
		{"127.0.0.1:40000", "127.0.0.1:8088", "Forwarded", true},
		{"127.0.0.1:40000", "127.0.0.1:8088", "X-Real-Ip", true},
		{"[::1]:40000", "localhost", "", true},
		// Another machine, whatever its Host says.
		{"192.0.2.7:40000", "192.0.2.1:8088", "", true},
		{"192.0.2.7:40000", "127.0.0.1", "", true},
		{"192.0.2.7:40000", "localhost", "", true},
		{"[2001:db8::7]:40000", "[2001:db8::1]:8088", "", true},
		{"not an address", "localhost", "", true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodPost, "/api/setup", nil)
		r.RemoteAddr, r.Host = c.remote, c.host
		if c.header != "" {
			r.Header.Set(c.header, "198.51.100.9")
		}
		if got := setupNeedsCode(r, proxies); got != c.want {
			t.Errorf("%s, Host %s, %q: needs code %v, want %v", c.remote, c.host, c.header, got, c.want)
		}
	}
}

// setupAs posts setup from remote with host as its Host header.
func setupAs(handler http.Handler, remote, host, code string) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(credentials{Username: "admin", Password: "correct-horse-battery", Confirm: "correct-horse-battery", Code: code})
	request := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(raw))
	request.RemoteAddr, request.Host = remote, host
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

// Without the code, setup makes no account for a name (a page's own name
// pointed at Overtide, DNS rebinding) nor for a client on another machine
// sending an address as its Host; with it, it does.
func TestSetupNeedsTheCode(t *testing.T) {
	for _, c := range []struct{ name, remote, host string }{
		{"by name", "127.0.0.1:40000", "rebound.example.org"},
		{"forged address Host", "192.0.2.7:40000", "192.0.2.1"},
		{"forged localhost Host", "192.0.2.7:40000", "localhost:8088"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, server := newAuthTestServerWith(t)
			handler := server.Handler()
			session := httptest.NewRequest(http.MethodGet, "/api/session", nil)
			session.RemoteAddr, session.Host = c.remote, c.host
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, session)
			if state := decode[sessionState](t, response); !state.NeedsSetup || !state.SetupCode {
				t.Fatalf("session: %+v", state)
			}
			for _, code := range []string{"", "WRONGCODE123"} {
				if response := setupAs(handler, c.remote, c.host, code); response.Code != http.StatusForbidden || sessionCookieFrom(response) != nil {
					t.Fatalf("code %q: status %d", code, response.Code)
				}
			}
			if server.inv.Config().Auth.Username != "" {
				t.Fatal("an account was made without the code")
			}
			code, err := server.currentSetupCode()
			if err != nil {
				t.Fatal(err)
			}
			if response := setupAs(handler, c.remote, c.host, " "+code+" "); response.Code != http.StatusOK || sessionCookieFrom(response) == nil {
				t.Fatalf("with the code: status %d %s", response.Code, response.Body.String())
			}
		})
	}
}
