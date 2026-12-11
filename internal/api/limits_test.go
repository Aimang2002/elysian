package api_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
)

// floodClient reuses its connections, so a flood does not run out of
// local ports.
var floodClient = &http.Client{Timeout: 30 * time.Second,
	Transport: &http.Transport{MaxIdleConns: 512, MaxIdleConnsPerHost: 512}}

// loginFrom posts a login as if from addr (X-Forwarded-For through the
// trusted local proxy) and returns the status.
func loginFrom(t *testing.T, e *env, addr, user, pw string) int {
	t.Helper()
	body := fmt.Sprintf(`{"username":%q,"password":%q}`, user, pw)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/auth/login", bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", addr)
	res, err := floodClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.StatusCode
}

func trustLocalProxy(c *config.Config) { c.HTTP.TrustedProxies = []string{"127.0.0.1/32"} }

// TestLoginLimitsPerSource is SPEC-0013 A1 at the API: 50 logins from one
// address within a second: about 10 are checked, the rest get 429 with
// Retry-After, and the refused ones leave no audit entry and no event.
func TestLoginLimitsPerSource(t *testing.T) {
	e := newEnv(t, trustLocalProxy)
	a0, f0 := records(t, e)
	ok, limited := 0, 0
	start := time.Now()
	for i := 0; i < 50; i++ {
		switch st := loginFrom(t, e, "203.0.113.5", "admin", "wrong password"); st {
		case http.StatusUnauthorized, http.StatusTooManyRequests:
			if st == http.StatusTooManyRequests {
				limited++
			} else {
				ok++
			}
		default:
			t.Fatalf("login %d: %d", i, st)
		}
	}
	elapsed := time.Since(start)
	// 5 failures lock the address (login_locked, also 429) and the rest
	// is refused: the checks are the burst at most.
	if ok > 10 || ok+limited != 50 {
		t.Fatalf("%d checked, %d refused in %v", ok, limited, elapsed)
	}
	// A clean address: the burst of 10 is checked, the rest refused.
	ok, limited = 0, 0
	start = time.Now()
	for i := 0; i < 50; i++ {
		switch loginFrom(t, e, "203.0.113.6", "admin", adminPassword) {
		case http.StatusOK:
			ok++
		case http.StatusTooManyRequests:
			limited++
		}
	}
	refill := 2 * time.Since(start).Seconds()
	if float64(ok) > 10+refill+1 || ok < 10 || ok+limited != 50 {
		t.Fatalf("correct password: %d checked, %d refused (refill %.1f)", ok, limited, refill)
	}
	a1, f1 := records(t, e)
	// One audit entry per checked attempt (4 failures and the one that
	// locked, the successful logins); none per refusal.
	if a1-a0 != 5+ok || f1-f0 != 5 {
		t.Fatalf("records: audit +%d (want %d), auth.failed +%d (want 5)", a1-a0, 5+ok, f1-f0)
	}
}

// TestLoginLimitsFlood is SPEC-0013 A1.2: 200 addresses logging in at the
// same time get at most the global rate of password checks; the owner,
// from an address that logged in before, still gets in during the flood.
func TestLoginLimitsFlood(t *testing.T) {
	e := newEnv(t, trustLocalProxy)
	if st := loginFrom(t, e, "198.51.100.77", "admin", adminPassword); st != http.StatusOK {
		t.Fatalf("first login: %d", st)
	}
	var checked, refused atomic.Int64
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			for ctx.Err() == nil {
				switch loginFrom(t, e, addr, "admin", "guess-"+addr) {
				case http.StatusUnauthorized:
					checked.Add(1)
				case http.StatusTooManyRequests, http.StatusServiceUnavailable:
					refused.Add(1)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}(fmt.Sprintf("192.0.2.%d", i))
	}
	time.Sleep(500 * time.Millisecond)
	// Three logins of the owner, each given a few tries: the requests
	// without credentials in progress are bounded too (A2), so one may
	// meet a 503 and is repeated, as a browser user would.
	owner := 0
	for i := 0; i < 3; i++ {
		for try := 0; try < 10; try++ {
			if loginFrom(t, e, "198.51.100.77", "admin", adminPassword) == http.StatusOK {
				owner++
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wg.Wait()
	secs := time.Since(start).Seconds()
	// Burst 10 plus 10 a second (and a small margin for timing).
	if max := 10 + 10*secs + 3; float64(checked.Load()) > max {
		t.Fatalf("%d password checks in %.1fs (max %.0f), %d refused", checked.Load(), secs, max, refused.Load())
	}
	if refused.Load() == 0 {
		t.Fatal("nothing was refused")
	}
	if owner != 3 {
		t.Fatalf("owner logged in %d of 3 times during the flood", owner)
	}
	t.Logf("%.1fs: %d checked, %d refused, owner 3/3", secs, checked.Load(), refused.Load())
}

// slowRequest starts a request without credentials from addr (through
// the trusted local proxy; "" for the TCP peer) whose body never finishes,
// so it stays in progress until stop is called or the panel's body
// deadline cuts it.
func slowRequest(t *testing.T, e *env, addr string) (stop func()) {
	t.Helper()
	// A raw connection: the request line, the headers and the start of
	// the body are on the wire at once (an http.Client may hold them in
	// its buffer), the rest never comes.
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	head := "POST /api/v1/auth/login HTTP/1.1\r\nHost: elysian.test\r\nContent-Type: application/json\r\nContent-Length: 100\r\n"
	if addr != "" {
		head += "X-Forwarded-For: " + addr + "\r\n"
	}
	if _, err := io.WriteString(conn, head+"\r\n"+`{"username":`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.Discard, conn) // the answer, if any, until closed
	}()
	return func() {
		_ = conn.Close()
		<-done
	}
}

// getFrom is a GET without credentials as if from addr.
func getFrom(t *testing.T, e *env, addr, path string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", e.srv.URL+path, nil)
	if addr != "" {
		req.Header.Set("X-Forwarded-For", addr)
	}
	res, err := floodClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	return res.StatusCode
}

// eventually repeats f until it reports true or 5 seconds pass.
func eventually(f func() bool) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if f() {
			return true
		}
	}
	return false
}

// TestUnauthenticatedBound is SPEC-0013 A2: requests without valid
// credentials in progress are bounded per address (here 2: one more gets
// 429) and in all (here 4: one more gets 503 with Retry-After, frontend
// paths included), while requests with a valid token or session are
// answered as usual; an address that logged in before (here also the
// test's own 127.0.0.1) passes the shared bound; the places come back when
// the requests end.
func TestUnauthenticatedBound(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		trustLocalProxy(c)
		c.HTTP.Limits.Unauthenticated, c.HTTP.Limits.UnauthenticatedPerAddress = 4, 2
		// The slow requests must hold their places for the whole test,
		// also on a loaded machine (the default cuts them off after 5s).
		c.HTTP.Limits.UnauthenticatedReadTimeout = core.Duration(time.Minute)
	})
	user := e.client("")
	if r := user.login("admin", adminPassword); r.status != 200 {
		t.Fatalf("login: %d", r.status)
	}
	if st := loginFrom(t, e, "198.51.100.77", "admin", adminPassword); st != 200 {
		t.Fatalf("known address login: %d", st)
	}
	tok := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	var stops []func()
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()
	// One address: two places, then 429.
	stops = append(stops, slowRequest(t, e, "203.0.113.1"), slowRequest(t, e, "203.0.113.1"))
	if !eventually(func() bool { return getFrom(t, e, "203.0.113.1", "/api/v1/healthz") == http.StatusTooManyRequests }) {
		t.Fatal("3rd request of one address was not refused")
	}
	// Another address still gets in.
	if st := getFrom(t, e, "203.0.113.2", "/api/v1/healthz"); st != 200 {
		t.Fatalf("second address: %d", st)
	}
	// Fill the shared places from two more addresses: 503 for a new one.
	stops = append(stops, slowRequest(t, e, "203.0.113.2"), slowRequest(t, e, "203.0.113.3"))
	var st int
	if !eventually(func() bool {
		st = getFrom(t, e, "203.0.113.9", "/api/v1/healthz")
		return st == http.StatusServiceUnavailable
	}) {
		t.Fatalf("5th request without credentials: %d", st)
	}
	// The frontend's files are not counted (a browser's first visit
	// fetches several in parallel): served while the API is full.
	for _, p := range []string{"/", "/login", "/assets/x.js"} {
		if st := getFrom(t, e, "203.0.113.1", p); st == http.StatusServiceUnavailable || st == http.StatusTooManyRequests {
			t.Fatalf("frontend path %s during the flood: %d", p, st)
		}
	}
	// A frontend path with a body is counted.
	preq, _ := http.NewRequest("POST", e.srv.URL+"/login", strings.NewReader("x"))
	preq.Header.Set("X-Forwarded-For", "203.0.113.9")
	if res, err := floodClient.Do(preq); err != nil || res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("frontend POST with a body: %v %v", res, err)
	} else {
		res.Body.Close()
	}
	// A refused credential is no credential.
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/v1/units", nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	req.Header.Set("Authorization", "Bearer ops_pat_not-a-token")
	if res, err := floodClient.Do(req); err != nil || res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("bad token: %v %v", res, err)
	} else {
		res.Body.Close()
	}
	// The known address reaches the login page and logs in.
	if st := getFrom(t, e, "198.51.100.77", "/"); st == http.StatusServiceUnavailable {
		t.Fatalf("known address, frontend: %d", st)
	}
	if st := loginFrom(t, e, "198.51.100.77", "admin", adminPassword); st != 200 {
		t.Fatalf("known address login during the flood: %d", st)
	}
	if r := tok.do("GET", "/units", nil, nil); r.status != 200 {
		t.Fatalf("token during the flood: %d %s", r.status, r.raw)
	}
	if r := user.do("GET", "/auth/me", nil, nil); r.status != 200 {
		t.Fatalf("session during the flood: %d %s", r.status, r.raw)
	}
	for _, stop := range stops {
		stop()
	}
	stops = nil
	if !eventually(func() bool { return getFrom(t, e, "203.0.113.9", "/api/v1/healthz") == 200 }) {
		t.Fatal("places not given back")
	}
}

// TestStaticNotCounted: 20 parallel GETs of frontend files from one
// address all get through while that address already holds its 4 places
// for API requests (here the bound is 2).
func TestStaticNotCounted(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		trustLocalProxy(c)
		c.HTTP.Limits.Unauthenticated, c.HTTP.Limits.UnauthenticatedPerAddress = 4, 2
	})
	stops := []func(){slowRequest(t, e, "203.0.113.1"), slowRequest(t, e, "203.0.113.1")}
	defer func() {
		for _, stop := range stops {
			stop()
		}
	}()
	if !eventually(func() bool { return getFrom(t, e, "203.0.113.1", "/api/v1/healthz") == http.StatusTooManyRequests }) {
		t.Fatal("API request of a full address was not refused")
	}
	var wg sync.WaitGroup
	var bad atomic.Int64
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if st := getFrom(t, e, "203.0.113.1", fmt.Sprintf("/assets/chunk-%d.js", i)); st == http.StatusTooManyRequests || st == http.StatusServiceUnavailable {
				bad.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if bad.Load() != 0 {
		t.Fatalf("%d of 20 frontend fetches refused", bad.Load())
	}
}

// TestUnauthenticatedBodyDeadline: a request without credentials that
// does not finish its body loses its place after
// unauthenticated_read_timeout.
func TestUnauthenticatedBodyDeadline(t *testing.T) {
	e := newEnv(t, func(c *config.Config) {
		c.HTTP.Limits.Unauthenticated, c.HTTP.Limits.UnauthenticatedPerAddress = 1, 1
		c.HTTP.Limits.UnauthenticatedReadTimeout = core.Duration(300 * time.Millisecond)
	})
	stop := slowRequest(t, e, "")
	defer stop()
	start := time.Now()
	if !eventually(func() bool { return getFrom(t, e, "", "/api/v1/healthz") != 200 }) {
		t.Fatal("the slow request never held the place")
	}
	if !eventually(func() bool { return getFrom(t, e, "", "/api/v1/healthz") == 200 }) {
		t.Fatal("the slow request kept its place")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("place given back after %v", d)
	}
}

// TestStreamLimits is SPEC-0013 A3: a principal's 9th stream gets 429, the
// panel's 65th too; closing a stream gives its slot back. Log follows
// count with event streams.
func TestStreamLimits(t *testing.T) {
	e := newEnv(t, nil)
	user := e.client("")
	if r := user.login("admin", adminPassword); r.status != 200 {
		t.Fatalf("login: %d", r.status)
	}
	user.submit("POST", "/units", unitYAML(t, "lim", false, ""), nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var cancels []context.CancelFunc
	open := func(c *client, path string) int {
		sctx, scancel := context.WithCancel(ctx)
		_, st := c.openSSE(sctx, path, nil)
		if st == 200 {
			cancels = append(cancels, scancel)
		} else {
			scancel()
		}
		return st
	}
	first := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	for i := 0; i < 8; i++ {
		if st := open(first, "/events/stream"); st != 200 {
			t.Fatalf("stream %d: %d", i+1, st)
		}
	}
	if st := open(first, "/events/stream"); st != http.StatusTooManyRequests {
		t.Fatalf("9th stream of one principal: %d", st)
	}
	// A log follow is a stream too.
	if st := open(first, "/units/local/process/lim/logs?follow=1"); st != http.StatusTooManyRequests {
		t.Fatalf("log follow as the 9th stream: %d", st)
	}
	// Closing one gives its slot back.
	cancels[0]()
	cancels = cancels[1:]
	deadline := time.Now().Add(5 * time.Second)
	st := 0
	for time.Now().Before(deadline) {
		if st = open(first, "/events/stream"); st == 200 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st != 200 {
		t.Fatalf("after closing one: %d", st)
	}
	// Seven more principals with 8 each: 64 in all, then the 65th.
	for p := 0; p < 7; p++ {
		c := e.client(e.token(core.ScopeRead, core.TokenKindToken))
		for i := 0; i < 8; i++ {
			if st := open(c, "/events/stream"); st != 200 {
				t.Fatalf("principal %d stream %d: %d", p, i, st)
			}
		}
	}
	other := e.client(e.token(core.ScopeRead, core.TokenKindToken))
	if st := open(other, "/events/stream"); st != http.StatusTooManyRequests {
		t.Fatalf("65th stream: %d", st)
	}
	for _, c := range cancels {
		c()
	}
	cancels = nil
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st = open(other, "/events/stream"); st == 200 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st != 200 {
		t.Fatalf("after closing all: %d", st)
	}
}

// TestLoginLimitsByPeer is SPEC-0013 C3 at the API: without
// trusted_proxies (or from a peer that is not one), a different forged
// X-Forwarded-For on every login does not get a fresh allowance: the rate
// limit counts the TCP peer.
func TestLoginLimitsByPeer(t *testing.T) {
	for name, mod := range map[string]func(*config.Config){
		"no trusted proxies":  nil,
		"peer is not a proxy": func(c *config.Config) { c.HTTP.TrustedProxies = []string{"10.9.9.9/32"} },
	} {
		e := newEnv(t, mod)
		ok, limited := 0, 0
		for i := 0; i < 30; i++ {
			switch st := loginFrom(t, e, fmt.Sprintf("198.51.100.%d", i+1), "admin", adminPassword); st {
			case http.StatusOK:
				ok++
			case http.StatusTooManyRequests:
				limited++
			default:
				t.Fatalf("%s: login %d: %d", name, i, st)
			}
		}
		// The burst of 10, plus what refills (2/s) while the loop runs.
		if ok > 13 || limited < 17 {
			t.Fatalf("%s: %d logins checked, %d refused: forged X-Forwarded-For escaped the limit", name, ok, limited)
		}
	}
}
