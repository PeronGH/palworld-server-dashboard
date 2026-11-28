package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/scrypt"
)

type AccessTier string

const (
	TierAdmin   AccessTier = "admin"
	TierMod     AccessTier = "mod"
	TierInvalid AccessTier = "invalid"
)

const (
	scryptN      = 16384
	scryptR      = 8
	scryptP      = 1
	scryptKeyLen = 32
	authCacheTTL = 5 * time.Minute
	demoPassword = "demo"
)

type authFileStore struct {
	Version   int     `json:"version"`
	Admin     string  `json:"admin"`
	Mod       *string `json:"mod"`
	UpdatedAt string  `json:"updatedAt"`
}

type cachedTier struct {
	tier AccessTier
	exp  time.Time
}

// AuthStore manages the panel's own admin and optional mod login credentials
// as scrypt hashes in a writable JSON file, with a short-lived in-memory cache
// for the per-request hot path.
type AuthStore struct {
	mu          sync.Mutex
	filePath    string
	seedAdmin   string
	seedMod     string
	demoMode    bool
	loaded      *authFileStore
	verifyCache map[[32]byte]cachedTier
}

func NewAuthStore(cfg Config) *AuthStore {
	return &AuthStore{
		filePath:    cfg.PanelAuthFile,
		seedAdmin:   cfg.PanelInitialAdminPass,
		seedMod:     cfg.PanelInitialModPass,
		demoMode:    cfg.DemoMode,
		verifyCache: make(map[[32]byte]cachedTier),
	}
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk, err := scrypt.Key([]byte(password), salt, scryptN, scryptR, scryptP, scryptKeyLen)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s",
		scryptN, scryptR, scryptP,
		base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(dk),
	), nil
}

func verifyHash(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return false
	}
	n, err1 := strconv.Atoi(parts[1])
	r, err2 := strconv.Atoi(parts[2])
	p, err3 := strconv.Atoi(parts[3])
	if err1 != nil || err2 != nil || err3 != nil || n <= 1 || r <= 0 || p <= 0 {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	expected, err := base64.StdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) == 0 {
		return false
	}
	actual, err := scrypt.Key([]byte(password), salt, n, r, p, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

func (s *AuthStore) loadLocked() *authFileStore {
	if s.loaded != nil {
		return s.loaded
	}
	if data, err := os.ReadFile(s.filePath); err == nil {
		var parsed authFileStore
		if json.Unmarshal(data, &parsed) == nil && parsed.Admin != "" {
			s.loaded = &parsed
			return s.loaded
		}
	}
	if s.seedAdmin == "" {
		return nil
	}
	if len(s.seedAdmin) < 6 {
		log.Println("[panel-auth] PANEL_INITIAL_ADMIN_PASSWORD is shorter than 6 characters — use a strong value.")
	}
	adminHash, err := hashPassword(s.seedAdmin)
	if err != nil {
		return nil
	}
	var modHash *string
	if s.seedMod != "" {
		h, err := hashPassword(s.seedMod)
		if err != nil {
			return nil
		}
		modHash = &h
	}
	store := &authFileStore{
		Version:   1,
		Admin:     adminHash,
		Mod:       modHash,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := s.saveLocked(store); err != nil {
		log.Printf("[panel-auth] failed to persist seeded auth store to %s: %v", s.filePath, err)
		s.loaded = store
	}
	return s.loaded
}

func (s *AuthStore) saveLocked(store *authFileStore) error {
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.filePath); err != nil {
		return err
	}
	s.loaded = store
	clear(s.verifyCache)
	return nil
}

func (s *AuthStore) VerifyTier(password string) AccessTier {
	if s.demoMode && password == demoPassword {
		return TierAdmin
	}
	if password == "" {
		return TierInvalid
	}

	key := sha256.Sum256([]byte(password))
	now := time.Now()

	s.mu.Lock()
	if hit, ok := s.verifyCache[key]; ok && hit.exp.After(now) {
		s.mu.Unlock()
		return hit.tier
	}
	store := s.loadLocked()
	var adminHash, modHash string
	if store != nil {
		adminHash = store.Admin
		if store.Mod != nil {
			modHash = *store.Mod
		}
	}
	s.mu.Unlock()

	if adminHash == "" {
		return TierInvalid
	}

	// Check mod first so a mod==admin collision resolves to the lower privilege.
	tier := TierInvalid
	if modHash != "" && verifyHash(password, modHash) {
		tier = TierMod
	} else if verifyHash(password, adminHash) {
		tier = TierAdmin
	}

	if tier != TierInvalid {
		s.mu.Lock()
		s.verifyCache[key] = cachedTier{tier: tier, exp: time.Now().Add(authCacheTTL)}
		s.mu.Unlock()
	}
	return tier
}

func (s *AuthStore) VerifyAdmin(password string) bool {
	return s.VerifyTier(password) == TierAdmin
}

func (s *AuthStore) IsModEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	store := s.loadLocked()
	return store != nil && store.Mod != nil && *store.Mod != ""
}

func (s *AuthStore) SetAdminPassword(newPassword string) error {
	hash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.loadLocked()
	next := &authFileStore{
		Version:   1,
		Admin:     hash,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if cur != nil {
		next.Mod = cur.Mod
	}
	return s.saveLocked(next)
}

func (s *AuthStore) SetModPassword(newPassword *string) error {
	var modHash *string
	if newPassword != nil {
		h, err := hashPassword(*newPassword)
		if err != nil {
			return err
		}
		modHash = &h
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.loadLocked()
	if cur == nil {
		return errors.New("panel auth not initialized")
	}
	next := &authFileStore{
		Version:   cur.Version,
		Admin:     cur.Admin,
		Mod:       modHash,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	return s.saveLocked(next)
}
