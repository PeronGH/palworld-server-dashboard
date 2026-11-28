package server

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	chatMaxFileBytes   = 4 * 1024 * 1024
	chatMaxCmdBytes    = 8 * 1024 * 1024
	chatCmdTimeout     = 5 * time.Second
	echoWindow         = 3 * time.Hour
	echoMaxCount       = 200
	chatMaxEvents      = 120
)

var (
	reCRILine = regexp.MustCompile(`^\S+ (?:stdout|stderr) [FP] (.*)$`)
	reChat    = regexp.MustCompile(`^\[([^\]]+)\]\s+\[CHAT\]\s+(.*)$`)
	reChatNm  = regexp.MustCompile(`^<([^>]+)>\s*(.*)$`)
	reJoin    = regexp.MustCompile(`^\[([^\]]+)\]\s+\[LOG\]\s+(.+?)\s+(?:[\d.:]+\s+)?(?:joined|connected) the server\.`)
	reLeave   = regexp.MustCompile(`^\[([^\]]+)\]\s+\[LOG\]\s+(.+?)\s+left the server\.`)
	reEcho    = regexp.MustCompile(`(?s)^(.{1,32}?):\s+(.*)$`)
)

type ChatEvent struct {
	Type string `json:"type"`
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
			Type: "chat",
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

func StripCRIPrefixes(text string) string {
	lines := strings.Split(text, "\n")
	changed := false
	for i, line := range lines {
		if m := reCRILine.FindStringSubmatch(line); m != nil {
			lines[i] = m[1]
			changed = true
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

func resolveNewestLogFile(pattern string) string {
	var candidates []string
	if strings.ContainsAny(pattern, "*?[") {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return ""
		}
		candidates = matches
	} else {
		candidates = []string{pattern}
	}

	bestPath := ""
	var bestMod time.Time
	for _, c := range candidates {
		info, err := os.Stat(c)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if bestPath == "" || info.ModTime().After(bestMod) {
			bestPath = c
			bestMod = info.ModTime()
		}
	}
	return bestPath
}

func readFileTail(path string, maxBytes int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	truncated := false
	if size > maxBytes {
		if _, err := f.Seek(size-maxBytes, io.SeekStart); err != nil {
			return "", err
		}
		truncated = true
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return "", err
	}
	text := string(data)
	if truncated {
		if idx := strings.IndexByte(text, '\n'); idx >= 0 {
			text = text[idx+1:]
		}
	}
	return text, nil
}

func ReadChatLog(ctx context.Context, cfg Config) (string, error) {
	if cfg.ChatLogFile != "" {
		path := resolveNewestLogFile(cfg.ChatLogFile)
		if path == "" {
			return "", nil
		}
		raw, err := readFileTail(path, chatMaxFileBytes)
		if err != nil {
			return "", err
		}
		return StripCRIPrefixes(strings.ReplaceAll(raw, "\x00", "")), nil
	}

	cmdCtx, cancel := context.WithTimeout(ctx, chatCmdTimeout)
	defer cancel()

	var cmd *exec.Cmd
	if cfg.DockerContainer != "" {
		cmd = exec.CommandContext(cmdCtx, "docker", "logs", "--since", "3h", cfg.DockerContainer)
	} else {
		cmd = exec.CommandContext(cmdCtx, "journalctl", "-u", cfg.SystemdUnit, "-o", "cat", "--since", "-3h", "--no-pager")
	}

	var buf limitedBuffer
	buf.limit = chatMaxCmdBytes
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil && buf.Len() == 0 {
		return "", err
	}
	return strings.ReplaceAll(buf.String(), "\x00", ""), nil
}

type limitedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remain := b.limit - b.Len()
	if remain <= 0 {
		return len(p), nil
	}
	if len(p) > remain {
		p = p[:remain]
	}
	return b.Buffer.Write(p)
}

func ParseChatEvents(raw string) []ChatEvent {
	events := make([]ChatEvent, 0)
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if m := reChat.FindStringSubmatch(line); m != nil {
			rest := strings.TrimSpace(m[2])
			name := ""
			text := rest
			if nm := reChatNm.FindStringSubmatch(rest); nm != nil {
				name = nm[1]
				text = nm[2]
			}
			events = append(events, ChatEvent{Type: "chat", TS: m[1], Name: name, Text: text})
			continue
		}
		if m := reJoin.FindStringSubmatch(line); m != nil {
			events = append(events, ChatEvent{Type: "join", TS: m[1], Name: strings.TrimSpace(m[2])})
			continue
		}
		if m := reLeave.FindStringSubmatch(line); m != nil {
			events = append(events, ChatEvent{Type: "leave", TS: m[1], Name: strings.TrimSpace(m[2])})
		}
	}
	return events
}

func MergeChatEvents(logEvents, echoes []ChatEvent) []ChatEvent {
	merged := make([]ChatEvent, 0, len(logEvents)+len(echoes))
	merged = append(merged, logEvents...)
	merged = append(merged, echoes...)
	sort.SliceStable(merged, func(i, j int) bool {
		return merged[i].TS < merged[j].TS
	})
	if len(merged) > chatMaxEvents {
		merged = merged[len(merged)-chatMaxEvents:]
	}
	return merged
}
