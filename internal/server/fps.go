package server

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"os"
	"path/filepath"
	"time"
)

const (
	fpsDefaultWindowMs = int64(60 * 60 * 1000)
	fpsMinWindowMs     = int64(5 * 60 * 1000)
	fpsMaxWindowMs     = int64(1440 * 60 * 1000)
	samplerHTTPTimeout = 4 * time.Second
)

type fpsRingFile struct {
	UpdatedAt *int64      `json:"updatedAt"`
	WindowMs  *int64      `json:"windowMs"`
	CadenceMs *int64      `json:"cadenceMs,omitempty"`
	Samples   []FpsSample `json:"samples"`
}

func resolveFpsWindowMs(raw *int64) int64 {
	if raw == nil {
		return fpsDefaultWindowMs
	}
	v := *raw
	if v < fpsMinWindowMs {
		return fpsMinWindowMs
	}
	if v > fpsMaxWindowMs {
		return fpsMaxWindowMs
	}
	return v
}

func sanitizeFpsSamples(samples []FpsSample, nowMs, windowMs int64) []FpsSample {
	out := make([]FpsSample, 0, len(samples))
	for _, s := range samples {
		if math.IsNaN(s.FPS) || math.IsInf(s.FPS, 0) {
			continue
		}
		if s.Timestamp > 0 && nowMs-s.Timestamp <= windowMs {
			out = append(out, s)
		}
	}
	return out
}

func ReadFpsRing(path string) FpsRingPayload {
	data, err := os.ReadFile(path)
	if err != nil {
		return FpsRingPayload{
			Available: false,
			Samples:   []FpsSample{},
			UpdatedAt: nil,
			WindowMs:  fpsDefaultWindowMs,
		}
	}
	var parsed fpsRingFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return FpsRingPayload{
			Available: false,
			Samples:   []FpsSample{},
			UpdatedAt: nil,
			WindowMs:  fpsDefaultWindowMs,
		}
	}
	windowMs := resolveFpsWindowMs(parsed.WindowMs)
	nowMs := time.Now().UnixMilli()
	return FpsRingPayload{
		Available: true,
		Samples:   sanitizeFpsSamples(parsed.Samples, nowMs, windowMs),
		UpdatedAt: parsed.UpdatedAt,
		WindowMs:  windowMs,
	}
}

func writeFpsRing(path string, samples []FpsSample, nowMs, windowMs, cadenceMs int64) error {
	payload, err := json.Marshal(fpsRingFile{
		UpdatedAt: &nowMs,
		WindowMs:  &windowMs,
		CadenceMs: &cadenceMs,
		Samples:   samples,
	})
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp")
	if err := os.WriteFile(tmp, payload, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func RunFpsSampler(ctx context.Context, cfg Config, client *PalworldClient) {
	if !client.Configured() {
		log.Println("[fps-sampler] PALWORLD_ADMIN_PASSWORD (or PALWORLD_REAL_ADMIN_PASSWORD) is not set — sampler not started")
		return
	}

	cadence := time.Duration(cfg.FpsSampleSeconds) * time.Second
	windowMs := int64(cfg.FpsWindowMinutes) * 60_000
	cadenceMs := cadence.Milliseconds()
	maxSamples := int(windowMs/cadenceMs) + 1

	samples := ReadFpsRing(cfg.FpsHistoryFile).Samples
	log.Printf("[fps-sampler] started (target %s/v1/api/metrics, loaded %d existing samples, cadence %ds, window %dmin -> %s)",
		cfg.PalworldRestURL, len(samples), cfg.FpsSampleSeconds, cfg.FpsWindowMinutes, cfg.FpsHistoryFile)

	state := "init"
	noteState := func(next, detail string) {
		if next == state {
			return
		}
		switch next {
		case "ok":
			if state == "init" {
				log.Println("[fps-sampler] REST reachable — sampling")
			} else {
				log.Println("[fps-sampler] REST reachable — sampling resumed")
			}
		case "down":
			log.Println("[fps-sampler] REST unreachable (server down?) — sampling paused, gap will show in history")
		case "unauthorized":
			log.Println("[fps-sampler] REST 401 — check PALWORLD_ADMIN_PASSWORD; retrying")
		case "write-error":
			log.Printf("[fps-sampler] cannot write %s (%s) — check PALWORLD_FPS_HISTORY_FILE points somewhere writable; retrying", cfg.FpsHistoryFile, detail)
		}
		state = next
	}

	tickOnce := func() {
		nowMs := time.Now().UnixMilli()
		reqCtx, cancel := context.WithTimeout(ctx, samplerHTTPTimeout)
		status, data, err := client.Do(reqCtx, "GET", []string{"metrics"}, nil)
		cancel()

		if err != nil {
			noteState("down", "")
			return
		}
		if status < 200 || status >= 300 {
			if status == 401 {
				noteState("unauthorized", "")
			} else {
				noteState("down", "")
			}
			return
		}

		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			noteState("down", "")
			return
		}
		rawFPS, ok := m["serverfps"].(float64)
		if !ok || math.IsNaN(rawFPS) || math.IsInf(rawFPS, 0) {
			log.Printf("[fps-sampler] WARN: /metrics response missing serverfps")
			return
		}
		if rawFPS > float64(cfg.FpsSaneMax) {
			log.Printf("[fps-sampler] DROP: serverfps=%v > FPS_SANE_MAX=%d (boot-window artifact) — sample discarded", rawFPS, cfg.FpsSaneMax)
			noteState("ok", "")
			return
		}

		samples = append(samples, FpsSample{Timestamp: nowMs, FPS: rawFPS})
		samples = sanitizeFpsSamples(samples, nowMs, windowMs)
		if len(samples) > maxSamples {
			samples = samples[len(samples)-maxSamples:]
		}
		if err := writeFpsRing(cfg.FpsHistoryFile, samples, nowMs, windowMs, cadenceMs); err != nil {
			noteState("write-error", err.Error())
			return
		}
		noteState("ok", "")
	}

	tickOnce()
	ticker := time.NewTicker(cadence)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickOnce()
		}
	}
}
