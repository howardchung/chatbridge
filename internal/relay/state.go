package relay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

type ForwardPair struct {
	ID    string `json:"id"`
	RoomA string `json:"roomA"`
	RoomB string `json:"roomB"`
}

type PersistentState struct {
	mu            sync.RWMutex
	commitMu      sync.Mutex
	path          string
	log           zerolog.Logger
	github        *githubCommitter
	RedactSenders []string      `json:"redactSenders,omitempty"`
	Forwards      []ForwardPair `json:"forwards"`
}

// SetLogger sets the logger used for GitHub commit reporting. Call once at
// startup, before the state is used concurrently.
func (s *PersistentState) SetLogger(log zerolog.Logger) {
	s.log = log
}

func LoadState(forwardsPath string) (*PersistentState, error) {
	if err := os.MkdirAll(filepath.Dir(forwardsPath), 0o700); err != nil {
		return nil, err
	}
	st := &PersistentState{
		path:     forwardsPath,
		log:      zerolog.Nop(),
		github:   githubCommitterFromEnv(),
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

func (s *PersistentState) saveLocked() ([]byte, error) {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(s.path, raw, 0o600); err != nil {
		return nil, err
	}
	return raw, nil
}

// prepareCommitLocked persists the state and acquires commitMu (still under
// mu) so GitHub commits happen in the same order as local saves. The caller
// must unlock mu, then call finishCommit with the returned content.
func (s *PersistentState) prepareCommitLocked() ([]byte, error) {
	raw, err := s.saveLocked()
	if err != nil {
		return nil, err
	}
	s.commitMu.Lock()
	return raw, nil
}

func (s *PersistentState) finishCommit(raw []byte, description string) error {
	defer s.commitMu.Unlock()
	return s.commitToGitHub(raw, description)
}

// commitToGitHub pushes the just-saved forwards.json to GitHub (when a token
// is configured), tagging the commit [skip ci] so it does not rerun CI.
func (s *PersistentState) commitToGitHub(content []byte, description string) error {
	if s.github == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	message := fmt.Sprintf("Update forwards.json: %s [skip ci]", description)
	if err := s.github.commit(ctx, content, message); err != nil {
		s.log.Warn().Err(err).Msg("Saved forwards.json locally but failed to commit to GitHub")
		return err
	}
	s.log.Info().
		Str("repo", s.github.repo).
		Str("branch", s.github.branch).
		Str("path", s.github.path).
		Msg("Committed forwards.json to GitHub")
	return nil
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
	if pair.ID == "" {
		buf := make([]byte, 6)
		_, _ = rand.Read(buf)
		pair.ID = hex.EncodeToString(buf)
	}
	s.Forwards = append(s.Forwards, pair)
	raw, err := s.prepareCommitLocked()
	s.mu.Unlock()
	if err != nil {
		return pair, err
	}
	if err := s.finishCommit(raw, fmt.Sprintf("add forward %s <-> %s", pair.RoomA, pair.RoomB)); err != nil {
		return pair, err
	}
	return pair, nil
}

func (s *PersistentState) RemoveForward(id string) (bool, error) {
	s.mu.Lock()
	for i, f := range s.Forwards {
		if f.ID == id {
			s.Forwards = append(s.Forwards[:i], s.Forwards[i+1:]...)
			raw, err := s.prepareCommitLocked()
			if err != nil {
				s.mu.Unlock()
				return true, err
			}
			s.mu.Unlock()
			if err := s.finishCommit(raw, fmt.Sprintf("remove forward %s", id)); err != nil {
				return true, err
			}
			return true, nil
		}
	}
	s.mu.Unlock()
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
	for _, existing := range s.RedactSenders {
		if existing == senderID {
			s.mu.Unlock()
			return nil
		}
	}
	s.RedactSenders = append(s.RedactSenders, senderID)
	raw, err := s.prepareCommitLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	return s.finishCommit(raw, fmt.Sprintf("redact sender %s", senderID))
}

func (s *PersistentState) RemoveRedactSender(senderID string) (bool, error) {
	s.mu.Lock()
	for i, existing := range s.RedactSenders {
		if existing == senderID {
			s.RedactSenders = append(s.RedactSenders[:i], s.RedactSenders[i+1:]...)
			raw, err := s.prepareCommitLocked()
			if err != nil {
				s.mu.Unlock()
				return true, err
			}
			s.mu.Unlock()
			if err := s.finishCommit(raw, fmt.Sprintf("remove redacted sender %s", senderID)); err != nil {
				return true, err
			}
			return true, nil
		}
	}
	s.mu.Unlock()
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
