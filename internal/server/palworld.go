package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const adminPasswordHeader = "X-Palworld-Admin-Password"

type Player struct {
	Name        string  `json:"name"`
	AccountName string  `json:"accountName"`
	PlayerID    string  `json:"playerId"`
	UserID      string  `json:"userId"`
	IP          string  `json:"ip"`
	Ping        float64 `json:"ping"`
	LocationX   float64 `json:"location_x"`
	LocationY   float64 `json:"location_y"`
	Level       float64 `json:"level"`
}

type ServerInfo struct {
	Version     string `json:"version"`
	ServerName  string `json:"servername"`
	Description string `json:"description"`
	WorldGUID   string `json:"worldguid"`
}

type ServerMetrics struct {
	ServerFPS        float64 `json:"serverfps"`
	CurrentPlayerNum float64 `json:"currentplayernum"`
	MaxPlayerNum     float64 `json:"maxplayernum"`
	ServerFrameTime  float64 `json:"serverframetime"`
	Uptime           float64 `json:"uptime"`
	Days             float64 `json:"days"`
	BaseCampNum      float64 `json:"basecampnum"`
}

type PublicInfo struct {
	ServerName  string `json:"servername"`
	Description string `json:"description"`
	Version     string `json:"version"`
}

type PublicPlayer struct {
	Name      string  `json:"name"`
	Level     float64 `json:"level"`
	Ping      float64 `json:"ping"`
	Hue       int     `json:"hue"`
	LocationX float64 `json:"location_x"`
	LocationY float64 `json:"location_y"`
}

// PublicOfflinePlayer is a known player who is not online right now.
type PublicOfflinePlayer struct {
	Name     string `json:"name"`
	LastSeen int64  `json:"lastSeen"`
}

type PublicSnapshot struct {
	Info        PublicInfo            `json:"info"`
	Metrics     ServerMetrics         `json:"metrics"`
	Players     []PublicPlayer        `json:"players"`
	Offline     []PublicOfflinePlayer `json:"offline"`
	Bases       []Base                `json:"bases"`
	GeneratedAt int64                 `json:"generatedAt"`
}

type FpsSample struct {
	Timestamp int64   `json:"timestamp"`
	FPS       float64 `json:"fps"`
}

type FpsRingPayload struct {
	Available bool        `json:"available"`
	Samples   []FpsSample `json:"samples"`
	UpdatedAt *int64      `json:"updatedAt"`
	WindowMs  int64       `json:"windowMs"`
}

type PlayerActivityEvent struct {
	Timestamp int64  `json:"timestamp"`
	Type      string `json:"type"`
	Name      string `json:"name"`
	UserID    string `json:"userId,omitempty"`
}

type PlayerActivityPayload struct {
	Available bool                  `json:"available"`
	Events    []PlayerActivityEvent `json:"events"`
	UpdatedAt *int64                `json:"updatedAt"`
}

var errMissingGamePassword = errors.New("Server proxy is not configured (missing PALWORLD_ADMIN_PASSWORD).")

// The panel flips to "disconnected" by matching this text, so transport failures
// must surface it verbatim rather than Go's own error string.
var errUpstreamUnreachable = errors.New("Failed to connect to server")

// clientError is the message safe to return to the browser: transport detail
// names the internal REST URL, so it stays in the server log.
func clientError(err error) string {
	if errors.Is(err, errUpstreamUnreachable) {
		return errUpstreamUnreachable.Error()
	}
	return err.Error()
}

type PalworldClient struct {
	baseURL    string
	authHeader string
	configured bool
	httpClient *http.Client
}

func NewPalworldClient(baseURL, password string) *PalworldClient {
	c := &PalworldClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: 15 * time.Second,
		},
	}
	if password != "" {
		c.configured = true
		c.authHeader = "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+password))
	}
	return c
}

func (c *PalworldClient) Configured() bool {
	return c.configured
}

func (c *PalworldClient) Do(ctx context.Context, method string, segments []string, body []byte) (int, []byte, error) {
	if !c.configured {
		return 0, nil, errMissingGamePassword
	}
	escaped := make([]string, len(segments))
	for i, seg := range segments {
		escaped[i] = url.PathEscape(seg)
	}
	target := c.baseURL + "/v1/api/" + strings.Join(escaped, "/")

	var reader io.Reader
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", c.authHeader)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %v", errUpstreamUnreachable, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("%w: %v", errUpstreamUnreachable, err)
	}
	return resp.StatusCode, data, nil
}

func (c *PalworldClient) GetRaw(ctx context.Context, endpoint string) (json.RawMessage, error) {
	status, data, err := c.Do(ctx, http.MethodGet, []string{endpoint}, nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("upstream %s responded with %d", endpoint, status)
	}
	if !json.Valid(data) {
		return nil, fmt.Errorf("upstream %s returned invalid JSON", endpoint)
	}
	return json.RawMessage(data), nil
}

func NormalizePlayers(raw []byte) []Player {
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		var wrapper struct {
			Players []map[string]any `json:"players"`
		}
		if err := json.Unmarshal(raw, &wrapper); err != nil {
			return []Player{}
		}
		list = wrapper.Players
	}
	out := make([]Player, 0, len(list))
	for _, item := range list {
		if item == nil {
			continue
		}
		name := firstString(item, "name", "nickname")
		if name == "" {
			name = "Unknown Player"
		}
		out = append(out, Player{
			Name:        name,
			AccountName: firstString(item, "accountName", "account_name"),
			PlayerID:    firstString(item, "playerId", "player_uid", "playerUid"),
			UserID:      firstString(item, "userId", "user_id"),
			IP:          firstString(item, "ip"),
			Ping:        firstNumber(item, "ping"),
			LocationX:   firstNumber(item, "location_x", "locationX"),
			LocationY:   firstNumber(item, "location_y", "locationY"),
			Level:       firstNumber(item, "level"),
		})
	}
	return out
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch s := v.(type) {
		case string:
			return s
		case float64:
			return strconv.FormatFloat(s, 'f', -1, 64)
		default:
			return fmt.Sprint(s)
		}
	}
	return ""
}

func firstNumber(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		v, ok := m[k]
		if !ok || v == nil {
			continue
		}
		switch n := v.(type) {
		case float64:
			if !math.IsNaN(n) && !math.IsInf(n, 0) {
				return n
			}
		case string:
			if f, err := strconv.ParseFloat(n, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				return f
			}
		}
	}
	return 0
}
