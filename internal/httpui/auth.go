package httpui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/overfin/overtide/internal/inventory"
)

const (
	sessionCookieName = "overtide_session"
	// sessionDuration is deliberately long: Overtide is a single-user app
	// meant to stay signed in on the devices you actually use, not a
	// multi-tenant service where a short session limits blast radius.
	sessionDuration = 30 * 24 * time.Hour
)

// loginLimiter throttles repeated failed login attempts per client address.
// Bcrypt's own per-attempt cost already slows brute-forcing, but does
// nothing to stop a sustained scripted run over hours; this adds an
// escalating lockout on top of it. It is intentionally in-memory and
// per-process — Overtide has one admin account and one process, so nothing
// durable is lost by resetting on restart.
type loginLimiter struct {
	mu    sync.Mutex
	state map[string]*loginAttemptState
}

type loginAttemptState struct {
	failures    int
	lockedUntil time.Time
	last        time.Time
}

// loginLimiterSize is how many addresses the limiter holds before it
// forgets those that stopped trying loginForgetAfter ago.
const (
	loginLimiterSize = 1000
	loginForgetAfter = time.Hour
)

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{state: map[string]*loginAttemptState{}}
}

// attempt counts one try from key before its password is checked, and
// reports whether it may go ahead, or for how much longer key is locked
// out. Counting before checking holds the limit against tries sent all
// at once; recordSuccess clears it. Past a small threshold, each try
// starts an escalating lockout (15s per try past it, capped at 5 minutes)
// rather than an unlimited-attempt password oracle.
func (limiter *loginLimiter) attempt(key string) (time.Duration, bool) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	now := time.Now()
	state := limiter.state[key]
	if state == nil {
		if len(limiter.state) >= loginLimiterSize {
			for k, old := range limiter.state {
				if now.Sub(old.last) > loginForgetAfter && !now.Before(old.lockedUntil) {
					delete(limiter.state, k)
				}
			}
		}
		// Still full (a burst from many addresses): the one heard from
		// longest ago makes room, one not locked out if there is one, so
		// the map never grows past its size.
		for len(limiter.state) >= loginLimiterSize {
			oldest, oldestLocked := "", ""
			for k, st := range limiter.state {
				if now.Before(st.lockedUntil) {
					if oldestLocked == "" || st.last.Before(limiter.state[oldestLocked].last) {
						oldestLocked = k
					}
				} else if oldest == "" || st.last.Before(limiter.state[oldest].last) {
					oldest = k
				}
			}
			if oldest == "" {
				oldest = oldestLocked
			}
			delete(limiter.state, oldest)
		}
		state = &loginAttemptState{}
		limiter.state[key] = state
	}
	if remaining := state.lockedUntil.Sub(now); remaining > 0 {
		return remaining, false
	}
	state.failures++
	state.last = now
	const freeAttempts = 4
	if state.failures > freeAttempts {
		backoff := time.Duration(state.failures-freeAttempts) * 15 * time.Second
		if backoff > 5*time.Minute {
			backoff = 5 * time.Minute
		}
		state.lockedUntil = now.Add(backoff)
	}
	return 0, true
}

// recordSuccess clears key's failure history after a correct login.
func (limiter *loginLimiter) recordSuccess(key string) {
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	delete(limiter.state, key)
}

// clientLoginKey identifies the caller for login throttling: the address
// of the connection, without its port, since the same browser reconnects
// on a new one every request. Behind a reverse proxy, every client comes
// from the proxy's address, so one guesser would lock the admin out too.
// When the connection comes from a trusted proxy (server.trusted_proxies),
// the client is read from X-Forwarded-For instead: the rightmost address
// that isn't a trusted proxy itself. Each proxy adds the address it heard
// from at the right, so what's left of that address is whatever the client
// sent, and never read. From anyone else, the header is ignored.
func clientLoginKey(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote, err := netip.ParseAddr(host)
	if err != nil || !isTrusted(remote, trusted) {
		return host
	}
	client := remote
	var entries []string
	for _, header := range r.Header.Values("X-Forwarded-For") {
		entries = append(entries, strings.Split(header, ",")...)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		address, err := netip.ParseAddr(strings.TrimSpace(entries[i]))
		if err != nil {
			// Not an address: nothing left of it can be believed, so the
			// last hop that could be stands.
			break
		}
		client = address.Unmap()
		if !isTrusted(client, trusted) {
			break
		}
	}
	return client.String()
}

// isTrusted reports whether address is one of the trusted proxies.
func isTrusted(address netip.Addr, trusted []netip.Prefix) bool {
	address = address.Unmap()
	for _, prefix := range trusted {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func newSessionToken() (string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(random), nil
}

// requestIsHTTPS reports whether the browser's connection to Overtide (not
// necessarily this process's own listener) was HTTPS, so the session
// cookie's Secure flag reflects reality whether Overtide terminates TLS
// itself or sits behind a reverse proxy that does.
func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   requestIsHTTPS(r),
		SameSite: http.SameSiteStrictMode,
	})
}

// startSession creates and persists a new session, then sets its cookie on
// the response. Used after both first-run setup and a normal login.
func (server *Server) startSession(w http.ResponseWriter, r *http.Request) error {
	token, err := newSessionToken()
	if err != nil {
		return err
	}
	expires := time.Now().Add(sessionDuration)
	if err := server.inv.Store().CreateSession(token, expires); err != nil {
		return err
	}
	setSessionCookie(w, r, token, expires)
	return nil
}

// authGate enforces Overtide's single-admin login in front of the API and
// the live updates. The panel's own files are open (they hold no data, and
// show the sign-in page); of the API, only what signing in needs is open.
// Without a database there are no sessions, so nothing else answers.
func (server *Server) authGate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") && !strings.HasPrefix(r.URL.Path, "/ui/") {
			next.ServeHTTP(w, r)
			return
		}
		if server.inv == nil || server.inv.Store() == nil {
			fail(w, http.StatusServiceUnavailable, "Overtide has no database: sign-in is unavailable")
			return
		}
		switch r.URL.Path {
		case "/api/session", "/api/setup", "/api/login":
			next.ServeHTTP(w, r)
			return
		}
		if server.signedIn(r) {
			next.ServeHTTP(w, r)
			return
		}
		fail(w, http.StatusUnauthorized, "signed out")
	})
}

// signedIn reports whether r comes with a valid session.
func (server *Server) signedIn(r *http.Request) bool {
	// No account (auth erased to set Overtide up again): no session holds.
	if server.inv.Config().Auth.Username == "" {
		return false
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	valid, _ := server.inv.Store().SessionValid(cookie.Value)
	return valid
}

// sessionState is where the browser stands: the account to make first,
// or signed in or not.
type sessionState struct {
	NeedsSetup bool `json:"needsSetup"`
	// SetupCode is whether setup asks for the code from the log.
	SetupCode bool   `json:"setupCode,omitempty"`
	SignedIn  bool   `json:"signedIn"`
	Username  string `json:"username,omitempty"`
}

func (server *Server) session(w http.ResponseWriter, r *http.Request) {
	cfg := server.inv.Config()
	state := sessionState{NeedsSetup: cfg.Auth.Username == ""}
	state.SetupCode = state.NeedsSetup && setupNeedsCode(r, cfg.Proxies)
	if !state.NeedsSetup && server.signedIn(r) {
		state.SignedIn, state.Username = true, cfg.Auth.Username
	}
	writeJSON(w, http.StatusOK, state)
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	// Confirm is the password again, at setup.
	Confirm string `json:"confirm"`
	// Code is the setup code from the log, when setup asks for it.
	Code string `json:"code"`
}

// setupNeedsCode reports whether setup must be given the code from the
// log: always, but for a browser on Overtide's own machine opening it by
// an address or localhost. What counts is the connection's own address
// (r.RemoteAddr), never a header: a client anywhere can send any Host.
// From loopback too, the code is asked when the panel is opened by a name
// (a hostile page can point a name of its own at Overtide, DNS rebinding,
// and the browser takes it for that page's own site), and when the
// connection comes from a reverse proxy: one listed in trusted proxies,
// or one saying it forwards (X-Forwarded-For, Forwarded, X-Real-IP). Its
// clients are anyone.
func setupNeedsCode(r *http.Request, trusted []netip.Prefix) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remote = r.RemoteAddr
	}
	address, err := netip.ParseAddr(remote)
	if err != nil || !address.Unmap().IsLoopback() || isTrusted(address, trusted) {
		return true
	}
	for _, header := range []string{"X-Forwarded-For", "Forwarded", "X-Real-Ip"} {
		if r.Header.Get(header) != "" {
			return true
		}
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if strings.EqualFold(host, "localhost") {
		return false
	}
	_, err = netip.ParseAddr(host)
	return err != nil
}

// setupCodeAlphabet leaves out letters and digits easily mixed up.
const setupCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// currentSetupCode is the setup code, made and written to the log the
// first time it's needed (at startup, while there is no account).
func (server *Server) currentSetupCode() (string, error) {
	server.setupMu.Lock()
	defer server.setupMu.Unlock()
	if server.setupCode != "" {
		return server.setupCode, nil
	}
	random := make([]byte, 12)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	code := make([]byte, len(random))
	for i, b := range random {
		code[i] = setupCodeAlphabet[int(b)%len(setupCodeAlphabet)]
	}
	server.setupCode = string(code)
	log.Printf("[auth] no admin account yet. Setup code, asked unless the panel is opened on this machine by an address or localhost: %s", server.setupCode)
	return server.setupCode, nil
}

// setup makes Overtide's one admin account. It works only while no account
// exists — once one does, it's refused instead of letting a second account
// overwrite the first.
func (server *Server) setup(w http.ResponseWriter, r *http.Request) {
	if server.inv.Config().Auth.Username != "" {
		fail(w, http.StatusConflict, "The account exists already: sign in.")
		return
	}
	var in credentials
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if setupNeedsCode(r, server.inv.Config().Proxies) {
		code, err := server.currentSetupCode()
		if err != nil {
			fail(w, http.StatusInternalServerError, err.Error())
			return
		}
		// Tries are limited as passwords are: the code is short enough
		// to type.
		key := clientLoginKey(r, server.inv.Config().Proxies)
		if remaining, ok := server.loginLimiter.attempt(key); !ok {
			fail(w, http.StatusTooManyRequests, fmt.Sprintf("Too many attempts. Try again in %d seconds.", int(remaining.Seconds())+1))
			return
		}
		given := strings.ToUpper(strings.TrimSpace(in.Code))
		if subtle.ConstantTimeCompare([]byte(given), []byte(code)) != 1 {
			fail(w, http.StatusForbidden, "Wrong setup code: Overtide writes it in its log at startup.")
			return
		}
		server.loginLimiter.recordSuccess(key)
	}
	if in.Password != in.Confirm {
		fail(w, http.StatusBadRequest, "Passwords do not match.")
		return
	}
	if err := server.inv.CreateAccount(strings.TrimSpace(in.Username), in.Password); errors.Is(err, inventory.ErrAccountExists) {
		fail(w, http.StatusConflict, "The account exists already: sign in.")
		return
	} else if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := server.startSession(w, r); err != nil {
		fail(w, http.StatusInternalServerError, "The account is made, but the session couldn't start: "+err.Error())
		return
	}
	done(w)
}

// passwordChecks bounds the password checks running at once.
var passwordChecks = make(chan struct{}, 2)

// takeCheck waits for one of passwordChecks' places, false when the
// request ended first; whoever gets one gives it back.
func takeCheck(r *http.Request) bool {
	select {
	case passwordChecks <- struct{}{}:
		return true
	case <-r.Context().Done():
		return false
	}
}

func (server *Server) login(w http.ResponseWriter, r *http.Request) {
	cfg := server.inv.Config()
	if cfg.Auth.Username == "" {
		fail(w, http.StatusConflict, "There is no account yet: set Overtide up.")
		return
	}
	var in credentials
	if err := readJSON(r, &in); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	key := clientLoginKey(r, cfg.Proxies)
	if remaining, ok := server.loginLimiter.attempt(key); !ok {
		fail(w, http.StatusTooManyRequests, fmt.Sprintf("Too many attempts. Try again in %d seconds.", int(remaining.Seconds())+1))
		return
	}
	// Both checks always run, even when the username is already known to be
	// wrong: short-circuiting past VerifyPassword's bcrypt comparison would
	// make a wrong username return near-instantly while a right-username-
	// wrong-password takes bcrypt's cost — a timing side-channel that
	// discloses the admin username without ever guessing its password.
	usernameCorrect := strings.EqualFold(strings.TrimSpace(in.Username), cfg.Auth.Username)
	// Two checks at a time: each is bcrypt's on purpose slow work, and
	// many sent at once (from many addresses) mustn't take every CPU.
	if !takeCheck(r) {
		return
	}
	passwordCorrect := cfg.VerifyPassword(in.Password)
	<-passwordChecks
	if !usernameCorrect || !passwordCorrect {
		fail(w, http.StatusUnauthorized, "Incorrect username or password.")
		return
	}
	server.loginLimiter.recordSuccess(key)
	if err := server.startSession(w, r); err != nil {
		fail(w, http.StatusInternalServerError, "Signed in, but the session couldn't start: "+err.Error())
		return
	}
	done(w)
}

func (server *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		_ = server.inv.Store().DeleteSession(cookie.Value)
	}
	clearSessionCookie(w, r)
	done(w)
}
