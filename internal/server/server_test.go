package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

func testConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	return Config{
		Host:                   "127.0.0.1",
		Port:                   "0",
		PanelAuthFile:          filepath.Join(dir, "panel-auth.json"),
		PanelInitialAdminPass:  "admin-secret",
		PanelInitialModPass:    "mod-secret",
		PalworldRestURL:        "http://127.0.0.1:8212",
		PalworldAdminPassword:  "game-secret",
		PublicViewEnabled:      false,
		FpsHistoryFile:         filepath.Join(dir, "fps-history.json"),
		PlayerActivityFile:     filepath.Join(dir, "player-activity.json"),
		RestartRequestPath:     filepath.Join(dir, "restart.request"),
	}
}

func TestAuthStoreAndPasswordUpdates(t *testing.T) {
	cfg := testConfig(t)
	store := NewAuthStore(cfg)

	if got := store.VerifyTier("admin-secret"); got != TierAdmin {
		t.Fatalf("expected admin, got %q", got)
	}
	if got := store.VerifyTier("mod-secret"); got != TierMod {
		t.Fatalf("expected mod, got %q", got)
	}
	if got := store.VerifyTier("wrong"); got != TierInvalid {
		t.Fatalf("expected invalid, got %q", got)
	}
	if !store.IsModEnabled() {
		t.Fatal("expected mod tier enabled")
	}

	if err := store.SetAdminPassword("new-admin-pw"); err != nil {
		t.Fatalf("SetAdminPassword: %v", err)
	}
	if got := store.VerifyTier("admin-secret"); got != TierInvalid {
		t.Fatalf("old admin password should fail after change, got %q", got)
	}
	if got := store.VerifyTier("new-admin-pw"); got != TierAdmin {
		t.Fatalf("new admin password should work, got %q", got)
	}

	// Reload from disk to verify persistence and scrypt format.
	reloaded := NewAuthStore(cfg)
	if got := reloaded.VerifyTier("new-admin-pw"); got != TierAdmin {
		t.Fatalf("reloaded store did not verify admin password: %q", got)
	}

	if err := reloaded.SetModPassword(nil); err != nil {
		t.Fatalf("SetModPassword(nil): %v", err)
	}
	if reloaded.IsModEnabled() {
		t.Fatal("expected mod tier disabled")
	}
	if got := reloaded.VerifyTier("mod-secret"); got != TierInvalid {
		t.Fatalf("disabled mod password should fail, got %q", got)
	}
}

func TestModTierAllowlistAndTraversalDefense(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `"}`))
	}))
	defer upstream.Close()

	cfg := testConfig(t)
	cfg.PalworldRestURL = upstream.URL
	srv := New(cfg, nil)
	srv.world.poll(context.Background())
	h := srv.Handler()

	// Allowed for mod
	req := httptest.NewRequest(http.MethodGet, "/api/palworld/players", nil)
	req.Header.Set(adminPasswordHeader, "mod-secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("mod GET players expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// Blocked for mod: shutdown, settings, encoded traversal, and literal traversal
	blocked := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/palworld/shutdown"},
		{http.MethodGet, "/api/palworld/settings"},
		{http.MethodPost, "/api/palworld/players%2F..%2Fshutdown"},
	}
	for _, tc := range blocked {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set(adminPasswordHeader, "mod-secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("mod %s %s expected 403, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Go ServeMux redirects uncleaned '..' paths; following the redirect still 403s.
	req = httptest.NewRequest(http.MethodPost, "/api/palworld/kick/../shutdown", nil)
	req.Header.Set(adminPasswordHeader, "mod-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected 307 canonical redirect for .. path, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, rec.Header().Get("Location"), nil)
	req.Header.Set(adminPasswordHeader, "mod-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("followed redirect expected 403, got %d", rec.Code)
	}

	// Admin can reach settings
	req = httptest.NewRequest(http.MethodGet, "/api/palworld/settings", nil)
	req.Header.Set(adminPasswordHeader, "admin-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET settings expected 200, got %d", rec.Code)
	}
}

func TestRateLimiterLockout(t *testing.T) {
	rl := NewRateLimiter(false)
	now := time.Now()
	rl.now = func() time.Time { return now }

	for i := range 4 {
		rl.RecordFailure("local")
		now = now.Add(2 * time.Second)
		if i < 3 && rl.IsLockedOut("local") {
			t.Fatalf("locked out too early at failure %d", i+1)
		}
	}
	if !rl.IsLockedOut("local") {
		t.Fatal("expected lockout after 4 failures")
	}

	now = now.Add(5 * time.Minute)
	if rl.IsLockedOut("local") {
		t.Fatal("expected lockout to expire after window")
	}
}

func TestPublicViewServesAllowlistedCache(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/api/info":
			_, _ = w.Write([]byte(`{"servername":"Pal","description":"Desc","version":"1.0","worldguid":"SECRET-GUID"}`))
		case "/v1/api/metrics":
			_, _ = w.Write([]byte(`{"serverfps":60,"currentplayernum":1,"maxplayernum":32,"serverframetime":16.5,"uptime":100,"days":5,"basecampnum":2}`))
		case "/v1/api/players":
			_, _ = w.Write([]byte(`{"players":[{"name":"Alice","userId":"steam_123","ip":"1.2.3.4","ping":20,"level":42,"location_x":10,"location_y":20}]}`))
		case "/v1/api/game-data":
			_, _ = w.Write([]byte(`{"ActorData":[
				{"Type":"PalBox","GuildID":"SECRET-GUILD-ID","GuildName":"Builders","LocationX":100,"LocationY":200},
				{"Type":"Character","UnitType":"Player","NickName":"Alice","userid":"steam_123","GuildID":"SECRET-GUILD-ID","GuildName":"Builders","LocationX":10,"LocationY":20}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	cfg := testConfig(t)
	cfg.PalworldRestURL = upstream.URL
	cfg.PublicViewEnabled = true
	cfg.PublicViewAnonymize = true
	// History holds one player who is offline now and the one who is online.
	history := `{"updatedAt":1,"events":[],"players":[{"userId":"steam_999","name":"Bob","lastSeen":1000},{"userId":"steam_123","name":"Alice","lastSeen":900}]}`
	if err := os.WriteFile(cfg.PlayerActivityFile, []byte(history), 0o644); err != nil {
		t.Fatal(err)
	}

	srv := New(cfg, nil)
	srv.world.activity = newActivityRecorder(cfg)
	srv.world.poll(context.Background())
	polled := hits.Load()
	h := srv.Handler()

	var raw string
	for range 5 {
		req := httptest.NewRequest(http.MethodGet, "/api/public-view", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		raw = rec.Body.String()
	}

	// Anonymous traffic is answered from the cache and never reaches the game server.
	if got := hits.Load(); got != polled {
		t.Fatalf("public requests reached upstream: %d calls after the poll's %d", got, polled)
	}

	for _, secret := range []string{"SECRET-GUID", "SECRET-GUILD-ID", "1.2.3.4", "steam_123", "Alice", "steam_999", "Bob"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("public-view leaked sensitive value %q in %s", secret, raw)
		}
	}

	var snap PublicSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if len(snap.Players) != 1 || !strings.HasPrefix(snap.Players[0].Name, "Player-") || snap.Players[0].Ping != 20 {
		t.Fatalf("expected one anonymized player with ping, got %+v", snap.Players)
	}
	if len(snap.Offline) != 1 || !strings.HasPrefix(snap.Offline[0].Name, "Player-") || snap.Offline[0].LastSeen != 1000 {
		t.Fatalf("expected only the absent player as offline, anonymized, got %+v", snap.Offline)
	}
	want := Base{GuildName: "Builders", Hue: hueOf("SECRET-GUILD-ID" + "Builders"), LocationX: 100, LocationY: 200}
	if len(snap.Bases) != 1 || snap.Bases[0] != want {
		t.Fatalf("expected the Palbox as a base, got %+v", snap.Bases)
	}
	if snap.Players[0].Hue != want.Hue {
		t.Fatalf("expected the player to share their guild's hue %d, got %d", want.Hue, snap.Players[0].Hue)
	}
}

func TestDiffPlayerActivity(t *testing.T) {
	prev := []TrackedPlayer{
		{Name: "Alice", UserID: "u1", PlayerID: "p1"},
		{Name: "Bob", UserID: "u2", PlayerID: "p2"},
	}
	curr := []TrackedPlayer{
		{Name: "Alice renamed", UserID: "u1", PlayerID: "p1"},
		{Name: "Carol", UserID: "u3", PlayerID: "p3"},
	}
	got := DiffPlayerActivity(prev, curr, 123)
	if len(got) != 2 || got[0] != (PlayerActivityEvent{Timestamp: 123, Type: "join", Name: "Carol", UserID: "u3"}) || got[1] != (PlayerActivityEvent{Timestamp: 123, Type: "leave", Name: "Bob", UserID: "u2"}) {
		t.Fatalf("unexpected diff: %+v", got)
	}
}

func TestChatParsingAndCRIStripping(t *testing.T) {
	raw := strings.Join([]string{
		"2026-07-01T10:00:00.000Z stdout F [2026-07-01 10:00:00] [LOG] Alice 127.0.0.1:1234 joined the server.",
		"2026-07-01T10:01:00.000Z stdout F [2026-07-01 10:01:00] [CHAT] <Alice> hello world",
		"2026-07-01T10:02:00.000Z stdout F [2026-07-01 10:02:00] [LOG] Alice left the server.",
	}, "\n")
	events := ParseChatEvents(StripCRIPrefixes(raw))
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d: %+v", len(events), events)
	}
	if events[0].Type != "join" || events[0].Name != "Alice" {
		t.Fatalf("unexpected join event: %+v", events[0])
	}
	if events[1].Type != "chat" || events[1].Name != "Alice" || events[1].Text != "hello world" {
		t.Fatalf("unexpected chat event: %+v", events[1])
	}
	if events[2].Type != "leave" || events[2].Name != "Alice" {
		t.Fatalf("unexpected leave event: %+v", events[2])
	}
}

func TestServerRestartAndDemoMode(t *testing.T) {
	cfg := testConfig(t)
	srv := New(cfg, nil)
	h := srv.Handler()

	// Mod cannot restart
	req := httptest.NewRequest(http.MethodPost, "/api/server-restart", bytes.NewBufferString(`{"waittime":60,"message":"Reboot"}`))
	req.Header.Set(adminPasswordHeader, "mod-secret")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("mod restart expected 403, got %d", rec.Code)
	}

	// Admin writes restart request + cancel files
	req = httptest.NewRequest(http.MethodPost, "/api/server-restart", bytes.NewBufferString(`{"waittime":60,"message":"Reboot"}`))
	req.Header.Set(adminPasswordHeader, "admin-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin restart expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(cfg.RestartRequestPath); err != nil {
		t.Fatalf("expected restart request file: %v", err)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/server-restart", nil)
	req.Header.Set(adminPasswordHeader, "admin-secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cancel expected 200, got %d", rec.Code)
	}
	if _, err := os.Stat(cfg.RestartCancelPath()); err != nil {
		t.Fatalf("expected restart cancel file: %v", err)
	}
}

func TestStaticHandlerRouting(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":               {Data: []byte("<h1>home</h1>")},
		"view.html":                {Data: []byte("<h1>view</h1>")},
		"docs.html":                {Data: []byte("<h1>docs</h1>")},
		"docs/security.html":       {Data: []byte("<h1>security</h1>")},
		"404.html":                 {Data: []byte("<h1>missing</h1>")},
		"_next/static/app.js":      {Data: []byte("console.log(1)")},
		"palworld-map/map.webp":    {Data: []byte("map-bytes")},
	}

	h := NewStaticHandler(fsys)

	cases := []struct {
		path      string
		wantCode  int
		wantSub   string
		wantCache string
	}{
		{"/", http.StatusOK, "home", "no-cache"},
		{"/view", http.StatusOK, "view", "no-cache"},
		{"/docs", http.StatusOK, "docs", "no-cache"},
		{"/docs/security", http.StatusOK, "security", "no-cache"},
		{"/_next/static/app.js", http.StatusOK, "console.log", "immutable"},
		{"/does-not-exist", http.StatusNotFound, "missing", "no-cache"},
	}

	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		body, _ := io.ReadAll(rec.Result().Body)
		if rec.Code != tc.wantCode {
			t.Fatalf("%s: expected status %d, got %d", tc.path, tc.wantCode, rec.Code)
		}
		if !strings.Contains(string(body), tc.wantSub) {
			t.Fatalf("%s: expected body containing %q, got %q", tc.path, tc.wantSub, string(body))
		}
		if !strings.Contains(rec.Header().Get("Cache-Control"), tc.wantCache) {
			t.Fatalf("%s: expected Cache-Control containing %q, got %q", tc.path, tc.wantCache, rec.Header().Get("Cache-Control"))
		}
	}

	// A browser holding the file revalidates with its ETag and gets no body back.
	req := httptest.NewRequest(http.MethodGet, "/palworld-map/map.webp", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	etag := rec.Header().Get("ETag")
	if rec.Code != http.StatusOK || etag == "" || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("asset: got %d etag=%q cache=%q", rec.Code, etag, rec.Header().Get("Cache-Control"))
	}
	req = httptest.NewRequest(http.MethodGet, "/palworld-map/map.webp", nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("revalidation: expected empty 304, got %d with %d bytes", rec.Code, rec.Body.Len())
	}

	// /map redirects to /
	req = httptest.NewRequest(http.MethodGet, "/map", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/" {
		t.Fatalf("/map expected 307 -> /, got %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestUnreachableGameServerReportsConnectFailure(t *testing.T) {
	// A listener that drops every connection fails the request at once on any platform.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	cfg := testConfig(t)
	cfg.PalworldRestURL = "http://" + ln.Addr().String()
	srv := New(cfg, nil)
	srv.world.poll(context.Background())
	h := srv.Handler()

	for path, wantCode := range map[string]int{
		"/api/server-snapshot": http.StatusBadGateway,
		"/api/palworld/info":   http.StatusInternalServerError,
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set(adminPasswordHeader, "admin-secret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		var body struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		// lib/server-context.tsx matches this text to show "disconnected".
		if rec.Code != wantCode || body.Error != "Failed to connect to server" {
			t.Fatalf("%s: got %d %q", path, rec.Code, body.Error)
		}
	}
}
