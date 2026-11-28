package server

import (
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

// fpsRecorder appends each polled FPS value to the on-disk history ring.
type fpsRecorder struct {
	cfg         Config
	samples     []FpsSample
	windowMs    int64
	cadenceMs   int64
	maxSamples  int
	writeFailed bool
}

func newFpsRecorder(cfg Config) *fpsRecorder {
	windowMs := int64(cfg.FpsWindowMinutes) * 60_000
	cadenceMs := int64(cfg.FpsSampleSeconds) * 1000
	samples := ReadFpsRing(cfg.FpsHistoryFile).Samples
	log.Printf("[fps-sampler] started (loaded %d existing samples, cadence %ds, window %dmin -> %s)",
		len(samples), cfg.FpsSampleSeconds, cfg.FpsWindowMinutes, cfg.FpsHistoryFile)
	return &fpsRecorder{
		cfg:        cfg,
		samples:    samples,
		windowMs:   windowMs,
		cadenceMs:  cadenceMs,
		maxSamples: int(windowMs/cadenceMs) + 1,
	}
}

func (r *fpsRecorder) record(metrics json.RawMessage) {
	var m struct {
		ServerFPS *float64 `json:"serverfps"`
	}
	if json.Unmarshal(metrics, &m) != nil || m.ServerFPS == nil || math.IsNaN(*m.ServerFPS) || math.IsInf(*m.ServerFPS, 0) {
		log.Printf("[fps-sampler] WARN: /metrics response missing serverfps")
		return
	}
	if *m.ServerFPS > float64(r.cfg.FpsSaneMax) {
		log.Printf("[fps-sampler] DROP: serverfps=%v > FPS_SANE_MAX=%d (boot-window artifact) — sample discarded", *m.ServerFPS, r.cfg.FpsSaneMax)
		return
	}

	nowMs := time.Now().UnixMilli()
	r.samples = append(r.samples, FpsSample{Timestamp: nowMs, FPS: *m.ServerFPS})
	r.samples = sanitizeFpsSamples(r.samples, nowMs, r.windowMs)
	if len(r.samples) > r.maxSamples {
		r.samples = r.samples[len(r.samples)-r.maxSamples:]
	}
	err := writeFpsRing(r.cfg.FpsHistoryFile, r.samples, nowMs, r.windowMs, r.cadenceMs)
	if err != nil && !r.writeFailed {
		log.Printf("[fps-sampler] cannot write %s (%v) — check PALWORLD_FPS_HISTORY_FILE points somewhere writable; retrying", r.cfg.FpsHistoryFile, err)
	}
	r.writeFailed = err != nil
}
