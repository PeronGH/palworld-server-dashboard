package server

import (
	"regexp"
	"sync"
	"time"
)

const (
	echoWindow   = 3 * time.Hour
	echoMaxCount = 120
)

var reEcho = regexp.MustCompile(`(?s)^(.{1,32}?):\s+(.*)$`)

type ChatEvent struct {
	TS   string `json:"ts"`
	Name string `json:"name"`
	Text string `json:"text,omitempty"`
}

type storedEcho struct {
	event ChatEvent
	at    time.Time
}

type AnnounceEchoStore struct {
	mu     sync.Mutex
	echoes []storedEcho
}

func NewAnnounceEchoStore() *AnnounceEchoStore {
	return &AnnounceEchoStore{}
}

func (s *AnnounceEchoStore) Record(message string) {
	now := time.Now()
	name := "SYSTEM"
	text := message
	if m := reEcho.FindStringSubmatch(message); m != nil {
		name = m[1]
		text = m[2]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.echoes = append(s.echoes, storedEcho{
		event: ChatEvent{
			TS:   now.Format("2006-01-02 15:04:05"),
			Name: name,
			Text: text,
		},
		at: now,
	})
	if len(s.echoes) > echoMaxCount {
		s.echoes = s.echoes[len(s.echoes)-echoMaxCount:]
	}
}

func (s *AnnounceEchoStore) List() []ChatEvent {
	cutoff := time.Now().Add(-echoWindow)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ChatEvent, 0, len(s.echoes))
	for _, e := range s.echoes {
		if !e.at.Before(cutoff) {
			out = append(out, e.event)
		}
	}
	return out
}
