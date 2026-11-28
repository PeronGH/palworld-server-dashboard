package server

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	activityPollInterval     = 15 * time.Second
	activityRetentionMs      = int64(30 * 24 * 60 * 60 * 1000)
	activityMaxEvents        = 10_000
	activityMaxResponseCount = 500
)

type TrackedPlayer struct {
	Name     string
	PlayerID string
	UserID   string
}

func trackedPlayerKey(p TrackedPlayer) string {
	if p.UserID != "" {
		return p.UserID
	}
	if p.PlayerID != "" {
		return p.PlayerID
	}
	return p.Name
}

func DiffPlayerActivity(previous, current []TrackedPlayer, timestamp int64) []PlayerActivityEvent {
	prevKeys := make(map[string]struct{}, len(previous))
	for _, p := range previous {
		prevKeys[trackedPlayerKey(p)] = struct{}{}
	}
	curKeys := make(map[string]struct{}, len(current))
	for _, p := range current {
		curKeys[trackedPlayerKey(p)] = struct{}{}
	}

	events := make([]PlayerActivityEvent, 0)
	for _, p := range current {
		if _, ok := prevKeys[trackedPlayerKey(p)]; !ok {
			events = append(events, PlayerActivityEvent{Timestamp: timestamp, Type: "join", Name: p.Name})
		}
	}
	for _, p := range previous {
		if _, ok := curKeys[trackedPlayerKey(p)]; !ok {
			events = append(events, PlayerActivityEvent{Timestamp: timestamp, Type: "leave", Name: p.Name})
		}
	}
	return events
}

type activityFile struct {
	UpdatedAt *int64                `json:"updatedAt"`
	Events    []PlayerActivityEvent `json:"events"`
}

func sanitizeActivityEvents(events []PlayerActivityEvent, nowMs int64) []PlayerActivityEvent {
	out := make([]PlayerActivityEvent, 0, len(events))
	for _, e := range events {
		if e.Timestamp <= 0 || e.Timestamp > nowMs || nowMs-e.Timestamp > activityRetentionMs {
			continue
		}
		if (e.Type != "join" && e.Type != "leave") || e.Name == "" {
			continue
		}
		out = append(out, e)
	}
	if len(out) > activityMaxEvents {
		out = out[len(out)-activityMaxEvents:]
	}
	return out
}

func readActivityFull(path string) PlayerActivityPayload {
	data, err := os.ReadFile(path)
	if err != nil {
		return PlayerActivityPayload{Available: false, Events: []PlayerActivityEvent{}, UpdatedAt: nil}
	}
	var parsed activityFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return PlayerActivityPayload{Available: false, Events: []PlayerActivityEvent{}, UpdatedAt: nil}
	}
	return PlayerActivityPayload{
		Available: true,
		Events:    sanitizeActivityEvents(parsed.Events, time.Now().UnixMilli()),
		UpdatedAt: parsed.UpdatedAt,
	}
}

func ReadPlayerActivity(path string) PlayerActivityPayload {
	p := readActivityFull(path)
	if len(p.Events) > activityMaxResponseCount {
		p.Events = p.Events[len(p.Events)-activityMaxResponseCount:]
	}
	return p
}

func writeActivityFile(path string, events []PlayerActivityEvent, nowMs int64) error {
	data, err := json.Marshal(activityFile{UpdatedAt: &nowMs, Events: events})
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func toTrackedPlayers(raw []byte) []TrackedPlayer {
	normalized := NormalizePlayers(raw)
	out := make([]TrackedPlayer, 0, len(normalized))
	for _, p := range normalized {
		name := strings.TrimSpace(p.Name)
		if name == "" || name == "Unknown Player" {
			continue
		}
		out = append(out, TrackedPlayer{Name: name, PlayerID: p.PlayerID, UserID: p.UserID})
	}
	return out
}

func RunPlayerActivitySampler(ctx context.Context, cfg Config, client *PalworldClient) {
	if !client.Configured() {
		log.Println("[player-activity] PALWORLD_ADMIN_PASSWORD is not set - sampler not started")
		return
	}

	stored := readActivityFull(cfg.PlayerActivityFile)
	events := stored.Events
	pendingWrite := !stored.Available
	var previous []TrackedPlayer
	hasPrevious := false
	state := "init"

	noteState := func(next string) {
		if next == state {
			return
		}
		switch next {
		case "ok":
			if state == "init" {
				log.Println("[player-activity] sampling")
			} else {
				log.Println("[player-activity] sampling resumed")
			}
		case "unauthorized":
			log.Println("[player-activity] REST 401 - check PALWORLD_ADMIN_PASSWORD; retrying")
		case "down":
			log.Println("[player-activity] REST unreachable - sampling paused")
		case "write-error":
			log.Println("[player-activity] cannot write history file; retrying")
		}
		state = next
	}

	tickOnce := func() {
		reqCtx, cancel := context.WithTimeout(ctx, samplerHTTPTimeout)
		status, data, err := client.Do(reqCtx, "GET", []string{"players"}, nil)
		cancel()

		if err != nil {
			hasPrevious = false
			previous = nil
			noteState("down")
			return
		}
		if status < 200 || status >= 300 {
			hasPrevious = false
			previous = nil
			if status == 401 {
				noteState("unauthorized")
			} else {
				noteState("down")
			}
			return
		}

		current := toTrackedPlayers(data)
		nowMs := time.Now().UnixMilli()
		beforePrune := len(events)
		pruned := sanitizeActivityEvents(events, nowMs)
		var newEvents []PlayerActivityEvent
		if hasPrevious {
			newEvents = DiffPlayerActivity(previous, current, nowMs)
		}
		events = append(pruned, newEvents...)
		if len(events) > activityMaxEvents {
			events = events[len(events)-activityMaxEvents:]
		}
		if len(newEvents) > 0 || len(pruned) != beforePrune {
			pendingWrite = true
		}
		previous = current
		hasPrevious = true

		if pendingWrite {
			if err := writeActivityFile(cfg.PlayerActivityFile, events, nowMs); err != nil {
				noteState("write-error")
				return
			}
			pendingWrite = false
		}
		noteState("ok")
	}

	tickOnce()
	ticker := time.NewTicker(activityPollInterval)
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
