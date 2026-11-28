package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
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

// activityRecorder turns successive rosters into join/leave events on disk.
type activityRecorder struct {
	path         string
	events       []PlayerActivityEvent
	pendingWrite bool
	previous     []TrackedPlayer
	hasPrevious  bool
	writeFailed  bool
}

func newActivityRecorder(cfg Config) *activityRecorder {
	stored := readActivityFull(cfg.PlayerActivityFile)
	log.Println("[player-activity] sampling")
	return &activityRecorder{
		path:         cfg.PlayerActivityFile,
		events:       stored.Events,
		pendingWrite: !stored.Available,
	}
}

// reset forgets the last roster after an outage, so the first roster back is a
// new baseline instead of a burst of joins.
func (r *activityRecorder) reset() {
	r.previous = nil
	r.hasPrevious = false
}

func (r *activityRecorder) record(players json.RawMessage) {
	current := toTrackedPlayers(players)
	nowMs := time.Now().UnixMilli()
	beforePrune := len(r.events)
	pruned := sanitizeActivityEvents(r.events, nowMs)
	var newEvents []PlayerActivityEvent
	if r.hasPrevious {
		newEvents = DiffPlayerActivity(r.previous, current, nowMs)
	}
	r.events = append(pruned, newEvents...)
	if len(r.events) > activityMaxEvents {
		r.events = r.events[len(r.events)-activityMaxEvents:]
	}
	if len(newEvents) > 0 || len(pruned) != beforePrune {
		r.pendingWrite = true
	}
	r.previous = current
	r.hasPrevious = true

	if !r.pendingWrite {
		return
	}
	err := writeActivityFile(r.path, r.events, nowMs)
	if err != nil && !r.writeFailed {
		log.Printf("[player-activity] cannot write %s (%v); retrying", r.path, err)
	}
	r.writeFailed = err != nil
	r.pendingWrite = err != nil
}
