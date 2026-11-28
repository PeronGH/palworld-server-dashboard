package server

import (
	"fmt"
	"math"
	"net/http"
	"time"
)

func DemoServerInfo() ServerInfo {
	return ServerInfo{
		Version:     "0.6.6-demo",
		ServerName:  "Demo Palworld Server",
		Description: "Read-only sample data for the public dashboard demo.",
		WorldGUID:   "demo-world",
	}
}

func DemoPlayers() []Player {
	return []Player{
		{Name: "LamballPilot", AccountName: "lamball", PlayerID: "101", UserID: "steam_demo_101", IP: "127.0.0.1", Ping: 28, LocationX: 1450, LocationY: -820, Level: 37},
		{Name: "CattivaOps", AccountName: "cattiva", PlayerID: "102", UserID: "steam_demo_102", IP: "127.0.0.1", Ping: 44, LocationX: -360, LocationY: 980, Level: 22},
		{Name: "AnubisAdmin", AccountName: "anubis", PlayerID: "103", UserID: "steam_demo_103", IP: "127.0.0.1", Ping: 19, LocationX: 720, LocationY: 260, Level: 50},
	}
}

func DemoMetrics() ServerMetrics {
	return ServerMetrics{
		ServerFPS:        58,
		CurrentPlayerNum: 3,
		MaxPlayerNum:     32,
		ServerFrameTime:  17.2,
		Uptime:           345600,
		Days:             128,
		BaseCampNum:      8,
	}
}

func DemoSettings() map[string]any {
	return map[string]any{
		"ServerName":         "Demo Palworld Server",
		"Difficulty":         "Normal",
		"ServerPlayerMaxNum": 32,
		"DeathPenalty":       "Item",
		"BaseCampMaxNum":     8,
		"RESTAPIEnabled":     true,
	}
}

func DemoFpsHistory(now time.Time) FpsRingPayload {
	nowMs := now.UnixMilli()
	samples := make([]FpsSample, 120)
	for i := range 120 {
		phase := float64(i) / 8.0
		fps := math.Round((55+math.Sin(phase)*4+math.Cos(phase/2)*2)*10) / 10
		samples[i] = FpsSample{
			Timestamp: nowMs - int64(119-i)*30_000,
			FPS:       fps,
		}
	}
	return FpsRingPayload{
		Available: true,
		Samples:   samples,
		UpdatedAt: &nowMs,
		WindowMs:  60 * 60 * 1000,
	}
}

func DemoChatEvents(now time.Time, echoes []ChatEvent) []ChatEvent {
	events := []ChatEvent{
		{Type: "join", TS: now.Add(-10 * time.Minute).UTC().Format(time.RFC3339Nano), Name: "LamballLarry"},
		{Type: "chat", TS: now.Add(-7 * time.Minute).UTC().Format(time.RFC3339Nano), Name: "CattivaCore", Text: "Demo server online."},
		{Type: "chat", TS: now.Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano), Name: "SparkitOps", Text: "Try announce, kick, ban, and restart safely."},
	}
	return append(events, echoes...)
}

func DemoPalworldResponse(decodedPath, method string, tier AccessTier) any {
	if method == http.MethodGet {
		switch decodedPath {
		case "info":
			return DemoServerInfo()
		case "metrics":
			return DemoMetrics()
		case "players":
			return map[string]any{"players": DemoPlayers()}
		case "settings":
			if tier == TierAdmin {
				return DemoSettings()
			}
		}
	}
	return map[string]any{
		"success": true,
		"message": fmt.Sprintf("Demo mode: %s /%s accepted, no real server changed.", method, decodedPath),
	}
}
