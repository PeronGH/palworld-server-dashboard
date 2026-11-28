package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

type PublicViewService struct {
	enabled   bool
	anonymize bool
	salt      string
}

func NewPublicViewService(cfg Config) *PublicViewService {
	saltBytes := make([]byte, 16)
	_, _ = rand.Read(saltBytes)
	return &PublicViewService{
		enabled:   cfg.PublicViewEnabled,
		anonymize: cfg.PublicViewAnonymize,
		salt:      hex.EncodeToString(saltBytes),
	}
}

func (p *PublicViewService) Enabled() bool {
	return p.enabled
}

func (p *PublicViewService) pseudonym(identity string) string {
	sum := sha256.Sum256([]byte(p.salt + ":" + identity))
	return "Player-" + hex.EncodeToString(sum[:2])
}

func (p *PublicViewService) toPublicPlayers(world World, players []Player) []PublicPlayer {
	out := make([]PublicPlayer, 0, len(players))
	for _, pl := range players {
		name := pl.Name
		if p.anonymize {
			name = p.pseudonym(playerIdentity(pl))
		}
		out = append(out, PublicPlayer{
			Name:      name,
			Level:     pl.Level,
			Ping:      pl.Ping,
			Hue:       world.PlayerHue(pl),
			LocationX: pl.LocationX,
			LocationY: pl.LocationY,
		})
	}
	return out
}

func toPublicInfo(raw []byte) PublicInfo {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return PublicInfo{
		ServerName:  firstString(m, "servername"),
		Description: firstString(m, "description"),
		Version:     firstString(m, "version"),
	}
}

func toPublicMetrics(raw []byte) ServerMetrics {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return ServerMetrics{
		ServerFPS:        firstNumber(m, "serverfps"),
		CurrentPlayerNum: firstNumber(m, "currentplayernum"),
		MaxPlayerNum:     firstNumber(m, "maxplayernum"),
		ServerFrameTime:  firstNumber(m, "serverframetime"),
		Uptime:           firstNumber(m, "uptime"),
		Days:             firstNumber(m, "days"),
		BaseCampNum:      firstNumber(m, "basecampnum"),
	}
}

// Snapshot rebuilds the public payload field by field from the cached world, so
// nothing reaches anonymous visitors unless it is picked here.
func (p *PublicViewService) Snapshot(world World) PublicSnapshot {
	online := NormalizePlayers(world.Players)
	return PublicSnapshot{
		Info:        toPublicInfo(world.Info),
		Metrics:     toPublicMetrics(world.Metrics),
		Players:     p.toPublicPlayers(world, online),
		Offline:     p.offlinePlayers(world.Known, online),
		Bases:       world.Bases,
		GeneratedAt: time.Now().UnixMilli(),
	}
}

// offlinePlayers lists known players who are not in the current roster, with
// when they were last seen. Names follow the same anonymization as online ones.
func (p *PublicViewService) offlinePlayers(known []KnownPlayer, online []Player) []PublicOfflinePlayer {
	onlineKeys := make(map[string]struct{}, len(online))
	for _, pl := range online {
		onlineKeys[knownKey(pl.UserID, pl.Name)] = struct{}{}
	}
	out := []PublicOfflinePlayer{}
	for _, pl := range known {
		if _, ok := onlineKeys[knownKey(pl.UserID, pl.Name)]; ok {
			continue
		}
		name := pl.Name
		if p.anonymize {
			name = p.pseudonym(knownKey(pl.UserID, pl.Name))
		}
		out = append(out, PublicOfflinePlayer{Name: name, LastSeen: pl.LastSeen})
	}
	return out
}
