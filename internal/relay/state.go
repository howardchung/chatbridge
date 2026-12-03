package relay

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type ForwardPair struct {
	ID    string `json:"id"`
	RoomA string `json:"roomA"`
	RoomB string `json:"roomB"`
}

type PersistentState struct {
	mu            sync.RWMutex
	path          string
	RedactSenders []string      `json:"redactSenders,omitempty"`
	Forwards      []ForwardPair `json:"forwards"`
}

func LoadState(forwardsPath string) (*PersistentState, error) {
	if err := os.MkdirAll(filepath.Dir(forwardsPath), 0o700); err != nil {
		return nil, err
	}
	st := &PersistentState{
		path:     forwardsPath,
		Forwards: []ForwardPair{},
	}
	raw, err := os.ReadFile(forwardsPath)
	if err == nil {
		_ = json.Unmarshal(raw, st)
		if st.Forwards == nil {
			st.Forwards = []ForwardPair{}
		}
	}
	return st, nil
}

func (s *PersistentState) saveLocked() error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.path, append(raw, '\n'), 0o600)
}

func (s *PersistentState) ListForwards() []ForwardPair {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ForwardPair, len(s.Forwards))
	copy(out, s.Forwards)
	return out
}

func (s *PersistentState) AddForward(pair ForwardPair) (ForwardPair, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if pair.ID == "" {
		buf := make([]byte, 6)
		_, _ = rand.Read(buf)
		pair.ID = hex.EncodeToString(buf)
	}
	s.Forwards = append(s.Forwards, pair)
	return pair, s.saveLocked()
}

func (s *PersistentState) RemoveForward(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, f := range s.Forwards {
		if f.ID == id {
			s.Forwards = append(s.Forwards[:i], s.Forwards[i+1:]...)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

func normalizeName(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	return strings.TrimPrefix(s, "#")
}

func matchesSelector(selector, platform, portalID, portalName string) bool {
	if selector == platform+":"+portalID {
		return true
	}
	namePrefix := platform + ":name:"
	if strings.HasPrefix(selector, namePrefix) && portalName != "" {
		want := normalizeName(strings.TrimPrefix(selector, namePrefix))
		return want == normalizeName(portalName)
	}
	return false
}

func (s *PersistentState) ListRedactSenders() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.RedactSenders))
	copy(out, s.RedactSenders)
	return out
}

func (s *PersistentState) ShouldRedactSender(senderKey, rawMXID, senderName string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.RedactSenders) == 0 {
		return false
	}
	keyLower := strings.ToLower(senderKey)
	mxidLower := strings.ToLower(rawMXID)
	nameLower := strings.TrimSpace(strings.ToLower(senderName))
	firstWord := strings.Fields(nameLower)
	for _, entry := range s.RedactSenders {
		want := strings.TrimSpace(strings.ToLower(entry))
		if want == "" {
			continue
		}
		if keyLower == want || mxidLower == want || nameLower == want || (len(firstWord) > 0 && firstWord[0] == want) {
			return true
		}
	}
	return false
}

func (s *PersistentState) FindTarget(platform, portalID, portalName string) (string, *ForwardPair) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.Forwards {
		f := &s.Forwards[i]
		if matchesSelector(f.RoomA, platform, portalID, portalName) {
			cp := *f
			return f.RoomB, &cp
		}
		if matchesSelector(f.RoomB, platform, portalID, portalName) {
			cp := *f
			return f.RoomA, &cp
		}
	}
	return "", nil
}
