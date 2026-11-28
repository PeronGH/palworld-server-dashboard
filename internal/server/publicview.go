package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"math"
	"sync"
	"time"
)

const (
	publicViewUpstreamTimeout = 10 * time.Second
	publicViewErrorHold       = 5 * time.Second
)

type publicFlight struct {
	done     chan struct{}
	snapshot PublicSnapshot
	err      error
}

type PublicViewService struct {
	enabled   bool
	anonymize bool
	demoMode  bool
	ttl       time.Duration
	salt      string
	client    *PalworldClient

	mu             sync.Mutex
	cached         *PublicSnapshot
	expiresAt      time.Time
	errorHoldUntil time.Time
	inFlight       *publicFlight
}

func NewPublicViewService(cfg Config, client *PalworldClient) *PublicViewService {
	saltBytes := make([]byte, 16)
	_, _ = rand.Read(saltBytes)
	return &PublicViewService{
		enabled:   cfg.PublicViewEnabled,
		anonymize: cfg.PublicViewAnonymize,
		demoMode:  cfg.DemoMode,
		ttl:       cfg.PublicViewCacheTTL(),
		salt:      hex.EncodeToString(saltBytes),
		client:    client,
	}
}

func (p *PublicViewService) Enabled() bool {
	return p.enabled
}

func (p *PublicViewService) pseudonym(player Player) string {
	identity := player.UserID
	if identity == "" {
		identity = player.PlayerID
	}
	if identity == "" {
		identity = player.Name
	}
	sum := sha256.Sum256([]byte(p.salt + ":" + identity))
	return "Player-" + hex.EncodeToString(sum[:2])
}

func (p *PublicViewService) toPublicPlayers(players []Player) []PublicPlayer {
	out := make([]PublicPlayer, 0, len(players))
	for _, pl := range players {
		name := pl.Name
		if p.anonymize {
			name = p.pseudonym(pl)
		}
		out = append(out, PublicPlayer{
			Name:      name,
			Level:     pl.Level,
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

func (p *PublicViewService) fetchSnapshot() (PublicSnapshot, error) {
	if !p.client.Configured() {
		return PublicSnapshot{}, errMissingGamePassword
	}
	ctx, cancel := context.WithTimeout(context.Background(), publicViewUpstreamTimeout)
	defer cancel()

	var (
		infoRaw, metricsRaw, playersRaw json.RawMessage
		infoErr, metricsErr, playersErr error
		wg                              sync.WaitGroup
	)
	wg.Add(3)
	go func() { defer wg.Done(); infoRaw, infoErr = p.client.GetRaw(ctx, "info") }()
	go func() { defer wg.Done(); metricsRaw, metricsErr = p.client.GetRaw(ctx, "metrics") }()
	go func() { defer wg.Done(); playersRaw, playersErr = p.client.GetRaw(ctx, "players") }()
	wg.Wait()

	if err := errors.Join(infoErr, metricsErr, playersErr); err != nil {
		return PublicSnapshot{}, err
	}
	return PublicSnapshot{
		Info:        toPublicInfo(infoRaw),
		Metrics:     toPublicMetrics(metricsRaw),
		Players:     p.toPublicPlayers(NormalizePlayers(playersRaw)),
		GeneratedAt: time.Now().UnixMilli(),
	}, nil
}

// Get returns the allowlisted public snapshot and remaining cache lifetime in seconds.
func (p *PublicViewService) Get() (PublicSnapshot, int, error) {
	if p.demoMode {
		info := DemoServerInfo()
		return PublicSnapshot{
			Info:        PublicInfo{ServerName: info.ServerName, Description: info.Description, Version: info.Version},
			Metrics:     DemoMetrics(),
			Players:     p.toPublicPlayers(DemoPlayers()),
			GeneratedAt: time.Now().UnixMilli(),
		}, int(p.ttl.Seconds()), nil
	}

	now := time.Now()
	p.mu.Lock()
	if p.cached != nil && p.expiresAt.After(now) {
		snap := *p.cached
		rem := max(1, int(math.Ceil(p.expiresAt.Sub(now).Seconds())))
		p.mu.Unlock()
		return snap, rem, nil
	}
	if p.errorHoldUntil.After(now) && p.inFlight == nil {
		p.mu.Unlock()
		return PublicSnapshot{}, 0, errors.New("cached upstream error")
	}
	if p.inFlight != nil {
		flight := p.inFlight
		p.mu.Unlock()
		<-flight.done
		if flight.err != nil {
			return PublicSnapshot{}, 0, flight.err
		}
		return flight.snapshot, max(1, int(math.Ceil(p.ttl.Seconds()))), nil
	}

	flight := &publicFlight{done: make(chan struct{})}
	p.inFlight = flight
	p.mu.Unlock()

	snap, err := p.fetchSnapshot()
	flight.snapshot = snap
	flight.err = err

	p.mu.Lock()
	p.inFlight = nil
	if err != nil {
		log.Printf("[public-view] snapshot error: %v", err)
		p.errorHoldUntil = time.Now().Add(publicViewErrorHold)
	} else {
		copied := snap
		p.cached = &copied
		p.expiresAt = time.Now().Add(p.ttl)
		p.errorHoldUntil = time.Time{}
	}
	p.mu.Unlock()
	close(flight.done)

	if err != nil {
		return PublicSnapshot{}, 0, err
	}
	return snap, max(1, int(math.Ceil(p.ttl.Seconds()))), nil
}
