package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	minPasswordLen   = 6
	maxRestartWait   = 1800
	maxBodyBytes     = 1 << 20
	maxChatMessage   = 1000
)

var modTierAllowlist = map[string]struct{}{
	"GET players":  {},
	"GET info":     {},
	"GET metrics":  {},
	"POST kick":    {},
	"POST ban":     {},
	"POST unban":   {},
}

type Server struct {
	cfg        Config
	auth       *AuthStore
	limiter    *RateLimiter
	palworld   *PalworldClient
	world      *WorldCache
	echoes     *AnnounceEchoStore
	publicView *PublicViewService
	staticFS   fs.FS
}

func New(cfg Config, staticFS fs.FS) *Server {
	pw := NewPalworldClient(cfg.PalworldRestURL, cfg.PalworldAdminPassword)
	return &Server{
		cfg:        cfg,
		auth:       NewAuthStore(cfg),
		limiter:    NewRateLimiter(cfg.RateLimitTrustProxy),
		palworld:   pw,
		world:      NewWorldCache(cfg, pw),
		echoes:     NewAnnounceEchoStore(),
		publicView: NewPublicViewService(cfg),
		staticFS:   staticFS,
	}
}

// RunWorldCache polls the game server until ctx ends.
func (s *Server) RunWorldCache(ctx context.Context) {
	s.world.Run(ctx)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/demo-mode", s.handleDemoMode)
	mux.HandleFunc("POST /api/auth-tier", s.handleAuthTier)
	mux.HandleFunc("GET /api/panel-auth/mod-password", s.handleGetModPassword)
	mux.HandleFunc("POST /api/panel-auth/mod-password", s.handlePostModPassword)
	mux.HandleFunc("POST /api/panel-auth/admin-password", s.handlePostAdminPassword)
	mux.HandleFunc("GET /api/palworld/{path...}", s.handlePalworldProxy)
	mux.HandleFunc("POST /api/palworld/{path...}", s.handlePalworldProxy)
	mux.HandleFunc("GET /api/server-snapshot", s.handleServerSnapshot)
	mux.HandleFunc("GET /api/fps-history", s.handleFpsHistory)
	mux.HandleFunc("GET /api/chat", s.handleGetChat)
	mux.HandleFunc("POST /api/chat", s.handlePostChat)
	mux.HandleFunc("POST /api/server-restart", s.handlePostRestart)
	mux.HandleFunc("DELETE /api/server-restart", s.handleDeleteRestart)
	mux.HandleFunc("GET /api/public-view", s.handlePublicView)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found"})
	})

	if s.staticFS != nil {
		mux.Handle("/", NewStaticHandler(s.staticFS))
	}

	return mux
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONRaw(w http.ResponseWriter, status int, raw []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func readJSONBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes)).Decode(dst)
}

func (s *Server) authenticateRequest(w http.ResponseWriter, r *http.Request) (AccessTier, bool) {
	ip := s.limiter.ClientIP(r)
	if s.limiter.IsLockedOut(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Try again later."})
		return TierInvalid, false
	}
	presented := r.Header.Get(adminPasswordHeader)
	tier := s.auth.VerifyTier(presented)
	if tier == TierInvalid {
		s.limiter.RecordFailure(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
		return TierInvalid, false
	}
	return tier, true
}

func (s *Server) handleDemoMode(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": s.cfg.DemoMode})
}

func (s *Server) handleAuthTier(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	_ = readJSONBody(r, &body)

	ip := s.limiter.ClientIP(r)
	if s.limiter.IsLockedOut(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"tier": string(TierInvalid), "error": "rate_limited"})
		return
	}

	tier := s.auth.VerifyTier(body.Password)
	if tier == TierInvalid {
		s.limiter.RecordFailure(ip)
	}
	writeJSON(w, http.StatusOK, map[string]string{"tier": string(tier)})
}

func (s *Server) handleGetModPassword(w http.ResponseWriter, r *http.Request) {
	ip := s.limiter.ClientIP(r)
	if s.limiter.IsLockedOut(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Try again later."})
		return
	}
	if !s.auth.VerifyAdmin(r.Header.Get(adminPasswordHeader)) {
		s.limiter.RecordFailure(ip)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Admin access required."})
		return
	}
	modEnabled := !s.cfg.DemoMode && s.auth.IsModEnabled()
	writeJSON(w, http.StatusOK, map[string]bool{"modEnabled": modEnabled})
}

func (s *Server) handlePostModPassword(w http.ResponseWriter, r *http.Request) {
	ip := s.limiter.ClientIP(r)
	if s.limiter.IsLockedOut(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Try again later."})
		return
	}
	if !s.auth.VerifyAdmin(r.Header.Get(adminPasswordHeader)) {
		s.limiter.RecordFailure(ip)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Admin access required."})
		return
	}

	var rawBody map[string]any
	if err := readJSONBody(r, &rawBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid request body."})
		return
	}

	val, present := rawBody["modPassword"]
	disable := false
	var modPassword string
	if !present || val == nil {
		disable = true
	} else if str, ok := val.(string); ok {
		modPassword = str
	} else {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "modPassword must be a string or null."})
		return
	}

	if !disable && utf8.RuneCountInString(modPassword) < minPasswordLen {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("Mod password must be at least %d characters.", minPasswordLen),
		})
		return
	}

	if s.cfg.DemoMode {
		writeJSON(w, http.StatusOK, map[string]any{
			"success":    true,
			"modEnabled": !disable,
			"message":    "Demo mode: mod access change skipped.",
		})
		return
	}

	var pwPtr *string
	if !disable {
		pwPtr = &modPassword
	}
	if err := s.auth.SetModPassword(pwPtr); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("Failed to update mod access: %v", err),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "modEnabled": !disable})
}

func (s *Server) handlePostAdminPassword(w http.ResponseWriter, r *http.Request) {
	ip := s.limiter.ClientIP(r)
	if s.limiter.IsLockedOut(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts. Try again later."})
		return
	}

	var body struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	_ = readJSONBody(r, &body)

	if !s.auth.VerifyAdmin(body.CurrentPassword) {
		s.limiter.RecordFailure(ip)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Current password is incorrect."})
		return
	}
	if utf8.RuneCountInString(body.NewPassword) < minPasswordLen {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("New password must be at least %d characters.", minPasswordLen),
		})
		return
	}
	if s.cfg.DemoMode {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"message": "Demo mode: password change skipped.",
		})
		return
	}

	if err := s.auth.SetAdminPassword(body.NewPassword); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("Failed to update password: %v", err),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

func extractProxySegments(r *http.Request) ([]string, string, bool) {
	escaped := r.URL.EscapedPath()
	const prefix = "/api/palworld/"
	if !strings.HasPrefix(escaped, prefix) {
		return nil, "", false
	}
	rawRest := strings.TrimPrefix(escaped, prefix)
	if rawRest == "" {
		return nil, "", false
	}
	rawParts := strings.Split(rawRest, "/")
	segments := make([]string, 0, len(rawParts))
	for _, part := range rawParts {
		if part == "" {
			continue
		}
		decoded, err := url.PathUnescape(part)
		if err != nil {
			return nil, "", false
		}
		segments = append(segments, decoded)
	}
	if len(segments) == 0 {
		return nil, "", false
	}
	return segments, strings.Join(segments, "/"), true
}

func (s *Server) handlePalworldProxy(w http.ResponseWriter, r *http.Request) {
	tier, ok := s.authenticateRequest(w, r)
	if !ok {
		return
	}

	segments, decodedPath, valid := extractProxySegments(r)
	if !valid {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid proxy path"})
		return
	}

	if tier == TierMod {
		if _, allowed := modTierAllowlist[r.Method+" "+decodedPath]; !allowed {
			writeJSON(w, http.StatusForbidden, map[string]string{
				"error": fmt.Sprintf("Forbidden: %q is not available to the mod tier", r.Method+" /"+decodedPath),
			})
			return
		}
	}

	if s.cfg.DemoMode {
		writeJSON(w, http.StatusOK, DemoPalworldResponse(decodedPath, r.Method, tier))
		return
	}

	if r.Method == http.MethodGet {
		if cached, ok := s.cachedRead(decodedPath); ok {
			cached(w)
			return
		}
	}

	if !s.palworld.Configured() {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": errMissingGamePassword.Error()})
		return
	}

	var body []byte
	if r.Method == http.MethodPost && strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
		_ = r.Body.Close()
		if err == nil && len(raw) > 0 && json.Valid(raw) {
			body = raw
		}
	}

	status, data, err := s.palworld.Do(r.Context(), r.Method, segments, body)
	if err != nil {
		log.Printf("[proxy] error: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": clientError(err)})
		return
	}

	if status < 200 || status >= 300 {
		msg := fmt.Sprintf("Server responded with %d: %s", status, string(data))
		if status == http.StatusUnauthorized {
			msg = "Palworld REST admin password is incorrect (check PALWORLD_ADMIN_PASSWORD or PALWORLD_REAL_ADMIN_PASSWORD)."
		}
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}

	if len(data) == 0 {
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
		return
	}
	if json.Valid(data) {
		writeJSONRaw(w, http.StatusOK, data)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": string(data)})
}

func (s *Server) handleServerSnapshot(w http.ResponseWriter, r *http.Request) {
	tier, ok := s.authenticateRequest(w, r)
	if !ok {
		return
	}

	if s.cfg.DemoMode {
		resp := map[string]any{
			"metrics": DemoMetrics(),
			"players": map[string]any{"players": DemoPlayers()},
		}
		if tier == TierAdmin {
			resp["fpsHistory"] = DemoFpsHistory(time.Now())
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	world, err := s.world.Snapshot()
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": clientError(err)})
		return
	}

	playerHues := map[string]int{}
	for _, player := range NormalizePlayers(world.Players) {
		playerHues[playerIdentity(player)] = world.PlayerHue(player)
	}
	resp := map[string]any{
		"metrics":    world.Metrics,
		"players":    world.Players,
		"playerHues": playerHues,
		"bases":      world.Bases,
	}
	if tier == TierAdmin {
		resp["fpsHistory"] = ReadFpsRing(s.cfg.FpsHistoryFile)
		resp["playerActivity"] = ReadPlayerActivity(s.cfg.PlayerActivityFile)
	}
	writeJSON(w, http.StatusOK, resp)
}

// cachedRead answers the proxy reads that the world cache already holds.
func (s *Server) cachedRead(endpoint string) (func(http.ResponseWriter), bool) {
	pick := map[string]func(World) json.RawMessage{
		"metrics": func(w World) json.RawMessage { return w.Metrics },
		"players": func(w World) json.RawMessage { return w.Players },
		"info":    func(w World) json.RawMessage { return w.Info },
	}[endpoint]
	if pick == nil {
		return nil, false
	}
	return func(w http.ResponseWriter) {
		world, err := s.world.Snapshot()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": clientError(err)})
			return
		}
		writeJSONRaw(w, http.StatusOK, pick(world))
	}, true
}

func (s *Server) handleFpsHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authenticateRequest(w, r); !ok {
		return
	}
	if s.cfg.DemoMode {
		writeJSON(w, http.StatusOK, DemoFpsHistory(time.Now()))
		return
	}
	writeJSON(w, http.StatusOK, ReadFpsRing(s.cfg.FpsHistoryFile))
}

func (s *Server) requireAdminForChat(w http.ResponseWriter, r *http.Request) bool {
	ip := s.limiter.ClientIP(r)
	if s.limiter.IsLockedOut(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many attempts."})
		return false
	}
	tier := s.auth.VerifyTier(r.Header.Get(adminPasswordHeader))
	if tier == TierInvalid {
		s.limiter.RecordFailure(ip)
	}
	if tier != TierAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden"})
		return false
	}
	return true
}

func (s *Server) handleGetChat(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminForChat(w, r) {
		return
	}
	if s.cfg.DemoMode {
		writeJSON(w, http.StatusOK, map[string]any{
			"events": DemoChatEvents(time.Now(), s.echoes.List()),
		})
		return
	}
	raw, err := ReadChatLog(r.Context(), s.cfg)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"events": []ChatEvent{}})
		return
	}
	merged := MergeChatEvents(ParseChatEvents(raw), s.echoes.List())
	writeJSON(w, http.StatusOK, map[string]any{"events": merged})
}

func (s *Server) handlePostChat(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminForChat(w, r) {
		return
	}
	var body struct {
		Message string `json:"message"`
	}
	_ = readJSONBody(r, &body)
	msg := strings.TrimSpace(body.Message)
	if msg == "" || utf8.RuneCountInString(msg) > maxChatMessage {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid message"})
		return
	}
	if s.cfg.DemoMode {
		s.echoes.Record(msg)
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
		return
	}
	if !s.palworld.Configured() {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": errMissingGamePassword.Error()})
		return
	}

	payload, _ := json.Marshal(map[string]string{"message": msg})
	status, data, err := s.palworld.Do(r.Context(), http.MethodPost, []string{"announce"}, payload)
	if err != nil {
		log.Printf("[chat] announce error: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": clientError(err)})
		return
	}
	if status < 200 || status >= 300 {
		writeJSON(w, status, map[string]string{
			"error": fmt.Sprintf("Server responded with %d: %s", status, string(data)),
		})
		return
	}
	s.echoes.Record(msg)
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

func (s *Server) requireAdminForRestart(w http.ResponseWriter, r *http.Request) bool {
	tier, ok := s.authenticateRequest(w, r)
	if !ok {
		return false
	}
	if tier != TierAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Forbidden: server restart is admin-only"})
		return false
	}
	return true
}

func (s *Server) handlePostRestart(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminForRestart(w, r) {
		return
	}

	waittime := 30
	message := "Server restarting"
	dryRun := false

	var body struct {
		Waittime *float64 `json:"waittime"`
		Message  *string  `json:"message"`
		DryRun   *bool    `json:"dryRun"`
	}
	if err := readJSONBody(r, &body); err == nil {
		if body.Waittime != nil && !math.IsNaN(*body.Waittime) && !math.IsInf(*body.Waittime, 0) {
			v := int(math.Floor(*body.Waittime))
			if v < 0 {
				v = 0
			} else if v > maxRestartWait {
				v = maxRestartWait
			}
			waittime = v
		}
		if body.Message != nil {
			runes := []rune(*body.Message)
			if len(runes) > 180 {
				runes = runes[:180]
			}
			message = string(runes)
		}
		if body.DryRun != nil {
			dryRun = *body.DryRun
		}
	}

	if s.cfg.DemoMode {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "waittime": waittime, "dryRun": true})
		return
	}

	payload, _ := json.Marshal(map[string]any{
		"waittime":    waittime,
		"message":     message,
		"dryRun":      dryRun,
		"requestedAt": time.Now().UnixMilli(),
	})
	if err := os.MkdirAll(filepath.Dir(s.cfg.RestartRequestPath), 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("Failed to queue restart: %v", err)})
		return
	}
	tmp := s.cfg.RestartRequestPath + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o660); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("Failed to queue restart: %v", err)})
		return
	}
	if err := os.Rename(tmp, s.cfg.RestartRequestPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("Failed to queue restart: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "waittime": waittime, "dryRun": dryRun})
}

func (s *Server) handleDeleteRestart(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminForRestart(w, r) {
		return
	}
	if s.cfg.DemoMode {
		writeJSON(w, http.StatusOK, map[string]bool{"success": true})
		return
	}
	payload, _ := json.Marshal(map[string]any{"cancelledAt": time.Now().UnixMilli()})
	if err := os.WriteFile(s.cfg.RestartCancelPath(), payload, 0o660); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("Failed to cancel restart: %v", err)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

func (s *Server) handlePublicView(w http.ResponseWriter, r *http.Request) {
	if !s.publicView.Enabled() {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Not found"})
		return
	}
	if s.cfg.DemoMode {
		info := DemoServerInfo()
		writeJSON(w, http.StatusOK, PublicSnapshot{
			Info:        PublicInfo{ServerName: info.ServerName, Description: info.Description, Version: info.Version},
			Metrics:     DemoMetrics(),
			Players:     s.publicView.toPublicPlayers(World{}, DemoPlayers()),
			Offline:     []PublicOfflinePlayer{},
			Bases:       []Base{},
			GeneratedAt: time.Now().UnixMilli(),
		})
		return
	}
	world, err := s.world.Snapshot()
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Game server is unreachable."})
		return
	}
	snap := s.publicView.Snapshot(world)
	w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", s.cfg.FpsSampleSeconds))
	writeJSON(w, http.StatusOK, snap)
}
