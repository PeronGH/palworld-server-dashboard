package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	activityRetentionMs      = int64(30 * 24 * 60 * 60 * 1000)
	activityMaxEvents        = 10_000
	activityMaxResponseCount = 500
	// How stale an online player's saved "last seen" may get before it is
	// rewritten, so a crash loses minutes of it, not the whole session.
	lastSeenRefreshMs = int64(5 * 60 * 1000)
	// The game lists a connecting player under this name until their character loads.
	placeholderPlayerName = "Option::None"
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

// KnownPlayer is everyone the dashboard has seen, online or not. Unlike the
// event list it is never pruned, so "last seen" survives the event retention.
type KnownPlayer struct {
	UserID   string `json:"userId,omitempty"`
	Name     string `json:"name"`
	LastSeen int64  `json:"lastSeen"`
}

// knownKey identifies a player across sessions: the user id when the game gave
// one, the name otherwise (history written before ids were recorded).
func knownKey(userID, name string) string {
	if userID != "" {
		return userID
	}
	return name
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
			events = append(events, PlayerActivityEvent{Timestamp: timestamp, Type: "join", Name: p.Name, UserID: p.UserID})
		}
	}
	for _, p := range previous {
		if _, ok := curKeys[trackedPlayerKey(p)]; !ok {
			events = append(events, PlayerActivityEvent{Timestamp: timestamp, Type: "leave", Name: p.Name, UserID: p.UserID})
		}
	}
	return events
}

type activityFile struct {
	UpdatedAt *int64                `json:"updatedAt"`
	Events    []PlayerActivityEvent `json:"events"`
	Players   []KnownPlayer         `json:"players,omitempty"`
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

func readActivityFile(path string) (activityFile, bool) {
	var parsed activityFile
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &parsed) != nil {
		return activityFile{}, false
	}
	return parsed, true
}

func ReadPlayerActivity(path string) PlayerActivityPayload {
	parsed, ok := readActivityFile(path)
	if !ok {
		return PlayerActivityPayload{Available: false, Events: []PlayerActivityEvent{}, UpdatedAt: nil}
	}
	events := sanitizeActivityEvents(parsed.Events, time.Now().UnixMilli())
	if len(events) > activityMaxResponseCount {
		events = events[len(events)-activityMaxResponseCount:]
	}
	return PlayerActivityPayload{Available: true, Events: events, UpdatedAt: parsed.UpdatedAt}
}

func writeActivityFile(path string, file activityFile) error {
	data, err := json.Marshal(file)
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
		// A placeholder-named player is still connecting; they are picked up on
		// the poll where their real name appears.
		if name == "" || name == "Unknown Player" || name == placeholderPlayerName {
			continue
		}
		out = append(out, TrackedPlayer{Name: name, PlayerID: p.PlayerID, UserID: p.UserID})
	}
	return out
}

// activityRecorder turns successive rosters into join/leave events and a
// last-seen record per player, both on disk.
type activityRecorder struct {
	path         string
	events       []PlayerActivityEvent
	known        map[string]*KnownPlayer
	pendingWrite bool
	savedAt      int64
	previous     []TrackedPlayer
	hasPrevious  bool
	writeFailed  bool
}

func newActivityRecorder(cfg Config) *activityRecorder {
	stored, ok := readActivityFile(cfg.PlayerActivityFile)
	r := &activityRecorder{
		path:         cfg.PlayerActivityFile,
		events:       stored.Events,
		known:        map[string]*KnownPlayer{},
		pendingWrite: !ok,
	}
	for _, player := range stored.Players {
		r.see(player.UserID, player.Name, player.LastSeen)
	}
	// History written before the last-seen record existed still tells us who played and when.
	for _, event := range stored.Events {
		if event.Name != placeholderPlayerName {
			r.see(event.UserID, event.Name, event.Timestamp)
		}
	}
	log.Printf("[player-activity] sampling (%d known players)", len(r.known))
	return r
}

// see records that a player existed at seenAt, keeping the newest name and time.
func (r *activityRecorder) see(userID, name string, seenAt int64) {
	entry := r.known[knownKey(userID, name)]
	if entry == nil {
		entry = &KnownPlayer{UserID: userID, Name: name}
		r.known[knownKey(userID, name)] = entry
		// The same player recorded by name alone, before ids were stored.
		if old := r.known[name]; userID != "" && old != nil && old.UserID == "" {
			entry.LastSeen = old.LastSeen
			delete(r.known, name)
		}
		r.pendingWrite = true
	}
	if seenAt >= entry.LastSeen {
		if entry.Name != name {
			r.pendingWrite = true
		}
		entry.Name = name
		entry.LastSeen = seenAt
	}
}

// knownPlayers lists everyone ever seen, most recent first.
func (r *activityRecorder) knownPlayers() []KnownPlayer {
	out := make([]KnownPlayer, 0, len(r.known))
	for _, entry := range r.known {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastSeen != out[j].LastSeen {
			return out[i].LastSeen > out[j].LastSeen
		}
		return out[i].Name < out[j].Name
	})
	return out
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
	for _, player := range current {
		r.see(player.UserID, player.Name, nowMs)
	}
	for _, event := range newEvents {
		if event.Type == "leave" {
			r.pendingWrite = true // the exact time they left is worth saving at once
			r.see(event.UserID, event.Name, nowMs)
		}
	}
	if len(current) > 0 && nowMs-r.savedAt > lastSeenRefreshMs {
		r.pendingWrite = true
	}
	r.previous = current
	r.hasPrevious = true

	if !r.pendingWrite {
		return
	}
	err := writeActivityFile(r.path, activityFile{UpdatedAt: &nowMs, Events: r.events, Players: r.knownPlayers()})
	if err != nil && !r.writeFailed {
		log.Printf("[player-activity] cannot write %s (%v); retrying", r.path, err)
	}
	r.writeFailed = err != nil
	r.pendingWrite = err != nil
	if err == nil {
		r.savedAt = nowMs
	}
}
