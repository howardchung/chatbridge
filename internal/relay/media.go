package relay

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix/id"
)

const mediaTTL = 2 * time.Minute

type cachedMedia struct {
	data      []byte
	expiresAt time.Time
}

// MediaStore is an ephemeral in-memory cache that holds media bytes only long enough
// for a relayed message to be uploaded to the destination platform (zero disk storage).
type MediaStore struct {
	serverName string
	mu         sync.Mutex
	items      map[string]cachedMedia
}

func NewMediaStore(serverName string) *MediaStore {
	m := &MediaStore{
		serverName: serverName,
		items:      make(map[string]cachedMedia),
	}
	go m.cleanupLoop()
	return m
}

func (m *MediaStore) cleanupLoop() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		now := time.Now()
		m.mu.Lock()
		for k, v := range m.items {
			if now.After(v.expiresAt) {
				delete(m.items, k)
			}
		}
		m.mu.Unlock()
	}
}

func (m *MediaStore) Put(data []byte) (id.ContentURIString, error) {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	mediaID := base64.RawURLEncoding.EncodeToString(buf)

	cp := make([]byte, len(data))
	copy(cp, data)

	m.mu.Lock()
	m.items[mediaID] = cachedMedia{
		data:      cp,
		expiresAt: time.Now().Add(mediaTTL),
	}
	m.mu.Unlock()

	return id.ContentURIString(fmt.Sprintf("mxc://%s/%s", m.serverName, mediaID)), nil
}

func (m *MediaStore) Get(uri id.ContentURIString) ([]byte, error) {
	s := strings.TrimPrefix(string(uri), "mxc://")
	parts := strings.SplitN(s, "/", 2)
	if len(parts) != 2 || parts[1] == "" {
		return nil, fmt.Errorf("invalid mxc uri: %s", uri)
	}
	mediaID := parts[1]

	m.mu.Lock()
	item, ok := m.items[mediaID]
	m.mu.Unlock()

	if !ok || time.Now().After(item.expiresAt) {
		return nil, fmt.Errorf("media expired or not found: %s", uri)
	}
	return item.data, nil
}
