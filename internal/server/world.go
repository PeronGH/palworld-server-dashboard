package server

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"
)

// Base is one guild base (a Palbox) reported by the game-data API.
type Base struct {
	GuildName string  `json:"guildName"`
	Hue       int     `json:"hue"`
	LocationX float64 `json:"location_x"`
	LocationY float64 `json:"location_y"`
}

// hueOf maps an identifier to a stable colour hue (0-359), so a guild keeps one
// colour on every map. Only the hue leaves the server, which is too coarse to
// identify anyone.
func hueOf(id string) int {
	sum := sha256.Sum256([]byte(id))
	return int(binary.BigEndian.Uint16(sum[:2])) % 360
}

// playerIdentity is the most stable identifier a roster entry carries; it
// matches the key the frontend uses for a player.
func playerIdentity(player Player) string {
	if player.UserID != "" {
		return player.UserID
	}
	if player.PlayerID != "" {
		return player.PlayerID
	}
	return player.Name
}

// World is the latest state read from the game server.
type World struct {
	Metrics json.RawMessage
	Players json.RawMessage
	Info    json.RawMessage
	Bases   []Base
	// GuildHues maps a player's user id to their guild's hue.
	GuildHues map[string]int
	// Known is everyone the activity history has seen, most recent first.
	Known []KnownPlayer
}

// PlayerHue is the colour a player is drawn in: their guild's, so players match
// their bases. Without game-data there is no guild, and each player gets their own.
func (w World) PlayerHue(player Player) int {
	if hue, ok := w.GuildHues[player.UserID]; ok {
		return hue
	}
	return hueOf(playerIdentity(player))
}

// WorldCache polls the game server on a fixed schedule and keeps the result in
// memory. Every read endpoint, the FPS ring, and the join/leave history are fed
// from it, so upstream load does not depend on how many browsers are open.
type WorldCache struct {
	cfg      Config
	client   *PalworldClient
	fps      *fpsRecorder
	activity *activityRecorder

	mu    sync.RWMutex
	world World
	err   error

	reachable   bool
	basesLogged bool
}

func NewWorldCache(cfg Config, client *PalworldClient) *WorldCache {
	return &WorldCache{
		cfg:    cfg,
		client: client,
		err:    fmt.Errorf("%w: no data yet", errUpstreamUnreachable),
	}
}

// Snapshot returns the cached world, or the reason there is none to serve.
func (c *WorldCache) Snapshot() (World, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.world, c.err
}

func (c *WorldCache) Run(ctx context.Context) {
	if !c.client.Configured() {
		c.fail(errMissingGamePassword)
		return
	}
	if c.cfg.FpsSamplerEnabled {
		c.fps = newFpsRecorder(c.cfg)
	}
	if c.cfg.PlayerActivityEnabled {
		c.activity = newActivityRecorder(c.cfg)
	}

	ticker := time.NewTicker(time.Duration(c.cfg.FpsSampleSeconds) * time.Second)
	defer ticker.Stop()

	for {
		c.poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *WorldCache) poll(ctx context.Context) {
	reqCtx, cancel := context.WithTimeout(ctx, samplerHTTPTimeout)
	defer cancel()

	world, err := c.fetch(reqCtx)
	if err != nil {
		c.fail(err)
		return
	}

	if c.fps != nil {
		c.fps.record(world.Metrics)
	}
	if c.activity != nil {
		c.activity.record(world.Players)
		world.Known = c.activity.knownPlayers()
	}

	c.mu.Lock()
	c.world, c.err = world, nil
	c.mu.Unlock()

	if !c.reachable {
		log.Println("[world] game server reachable — polling")
		c.reachable = true
	}
}

func (c *WorldCache) fetch(ctx context.Context) (World, error) {
	var world World
	var err error
	if world.Metrics, err = c.client.GetRaw(ctx, "metrics"); err != nil {
		return World{}, err
	}
	if world.Players, err = c.client.GetRaw(ctx, "players"); err != nil {
		return World{}, err
	}
	if world.Info, err = c.client.GetRaw(ctx, "info"); err != nil {
		return World{}, err
	}
	world.Bases, world.GuildHues = c.fetchGameData(ctx)
	return world, nil
}

func (c *WorldCache) fail(err error) {
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()

	if c.reachable || errors.Is(err, errMissingGamePassword) {
		log.Printf("[world] game server unavailable: %v", err)
	}
	c.reachable = false
	if c.activity != nil {
		c.activity.reset()
	}
}

// fetchGameData reads Palbox positions and each online player's guild from the
// optional game-data API. Servers started without -enable-gamedata-api answer
// 404, which only hides the bases.
func (c *WorldCache) fetchGameData(ctx context.Context) ([]Base, map[string]int) {
	status, data, err := c.client.Do(ctx, http.MethodGet, []string{"game-data"}, nil)
	var payload struct {
		ActorData []struct {
			Type      string
			UnitType  string
			UserID    string `json:"userid"`
			GuildID   string
			GuildName string
			LocationX float64
			LocationY float64
		}
	}
	if err != nil || status != http.StatusOK || json.Unmarshal(data, &payload) != nil {
		if !c.basesLogged {
			log.Printf("[world] game-data API unavailable (status %d) — bases hidden; start PalServer with -enable-gamedata-api", status)
			c.basesLogged = true
		}
		return []Base{}, nil
	}
	c.basesLogged = false

	bases := []Base{}
	guildHues := map[string]int{}
	for _, actor := range payload.ActorData {
		hue := hueOf(actor.GuildID + actor.GuildName)
		switch {
		case actor.Type == "PalBox":
			bases = append(bases, Base{GuildName: actor.GuildName, Hue: hue, LocationX: actor.LocationX, LocationY: actor.LocationY})
		case actor.UnitType == "Player" && actor.UserID != "":
			guildHues[actor.UserID] = hue
		}
	}
	return bases, guildHues
}
