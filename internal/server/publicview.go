package server

import (
	"encoding/json"
	"time"
)

func toPublicPlayers(world World, players []Player) []PublicPlayer {
	out := make([]PublicPlayer, 0, len(players))
	for _, pl := range players {
		out = append(out, PublicPlayer{
			Name:      pl.Name,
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

// publicSnapshot rebuilds the public payload field by field from the cached world, so
// nothing reaches anonymous visitors unless it is picked here.
func publicSnapshot(world World) PublicSnapshot {
	online := NormalizePlayers(world.Players)
	return PublicSnapshot{
		Info:        toPublicInfo(world.Info),
		Metrics:     toPublicMetrics(world.Metrics),
		Players:     toPublicPlayers(world, online),
		Offline:     offlinePlayers(world.Known, online),
		Bases:       world.Bases,
		GeneratedAt: time.Now().UnixMilli(),
	}
}

// offlinePlayers lists known players who are not in the current roster, with
// when they were last seen.
func offlinePlayers(known []KnownPlayer, online []Player) []PublicOfflinePlayer {
	onlineKeys := make(map[string]struct{}, len(online))
	for _, pl := range online {
		onlineKeys[knownKey(pl.UserID, pl.Name)] = struct{}{}
	}
	out := []PublicOfflinePlayer{}
	for _, pl := range known {
		if _, ok := onlineKeys[knownKey(pl.UserID, pl.Name)]; ok {
			continue
		}
		out = append(out, PublicOfflinePlayer{Name: pl.Name, LastSeen: pl.LastSeen})
	}
	return out
}
