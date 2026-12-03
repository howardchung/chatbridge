package relay

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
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

func (s *PersistentState) MarshalPrettyJSON() ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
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

func (s *PersistentState) ListRedactSenders() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.RedactSenders))
	copy(out, s.RedactSenders)
	return out
}

func (s *PersistentState) AddRedactSender(senderID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.RedactSenders {
		if existing == senderID {
			return nil
		}
	}
	s.RedactSenders = append(s.RedactSenders, senderID)
	return s.saveLocked()
}

func (s *PersistentState) RemoveRedactSender(senderID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.RedactSenders {
		if existing == senderID {
			s.RedactSenders = append(s.RedactSenders[:i], s.RedactSenders[i+1:]...)
			return true, s.saveLocked()
		}
	}
	return false, nil
}

func (s *PersistentState) ShouldRedactSender(senderID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, id := range s.RedactSenders {
		if id == senderID {
			return true
		}
	}
	return false
}

func (s *PersistentState) FindTarget(roomID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, f := range s.Forwards {
		if f.RoomA == roomID {
			return f.RoomB
		}
		if f.RoomB == roomID {
			return f.RoomA
		}
	}
	return ""
}
