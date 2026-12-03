package relay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/bridgev2/status"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

const (
	ServerName = "chatbridge.local"
	BotUserID  = id.UserID("@chatbridge:chatbridge.local")
)

func genEventID() id.EventID {
	buf := make([]byte, 12)
	_, _ = rand.Read(buf)
	return id.EventID("$" + base64.RawURLEncoding.EncodeToString(buf))
}

const maxCachedEvents = 500

// RelayMatrixConnector implements bridgev2.MatrixConnector in-memory with zero Matrix homeserver.
type RelayMatrixConnector struct {
	Platform string // "discord" | "meta" | "signal"
	Label    string // "Discord" | "Messenger" | "Signal"
	Hub      *Hub
	Bridge   *bridgev2.Bridge

	mu           sync.RWMutex
	displayNames map[id.UserID]string
	events       map[id.EventID]*event.Event
	eventOrder   []id.EventID
}

func NewRelayMatrixConnector(platform, label string, hub *Hub) *RelayMatrixConnector {
	return &RelayMatrixConnector{
		Platform:     platform,
		Label:        label,
		Hub:          hub,
		displayNames: make(map[id.UserID]string),
		events:       make(map[id.EventID]*event.Event),
	}
}

func (c *RelayMatrixConnector) Init(br *bridgev2.Bridge) {
	c.Bridge = br
}

func (c *RelayMatrixConnector) Start(_ context.Context) error { return nil }
func (c *RelayMatrixConnector) PreStop()                      {}
func (c *RelayMatrixConnector) Stop()                         {}

func (c *RelayMatrixConnector) GetCapabilities() *bridgev2.MatrixCapabilities {
	return &bridgev2.MatrixCapabilities{
		AutoJoinInvites: true,
	}
}

func (c *RelayMatrixConnector) prefix() string {
	return "@" + c.Platform + "_"
}

func (c *RelayMatrixConnector) ParseGhostMXID(userID id.UserID) (networkid.UserID, bool) {
	s := string(userID)
	suffix := ":" + ServerName
	if !strings.HasPrefix(s, c.prefix()) || !strings.HasSuffix(s, suffix) {
		return "", false
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(s, c.prefix()), suffix)
	return networkid.UserID(inner), true
}

func (c *RelayMatrixConnector) FormatGhostMXID(userID networkid.UserID) id.UserID {
	return id.UserID(fmt.Sprintf("%s%s:%s", c.prefix(), userID, ServerName))
}

func (c *RelayMatrixConnector) BotIntent() bridgev2.MatrixAPI {
	return &RelayMatrixAPI{
		conn: c,
		mxid: id.UserID(fmt.Sprintf("@%sbot:%s", c.Platform, ServerName)),
	}
}

func (c *RelayMatrixConnector) GhostIntent(userID networkid.UserID) bridgev2.MatrixAPI {
	return &RelayMatrixAPI{
		conn: c,
		mxid: c.FormatGhostMXID(userID),
	}
}

func (c *RelayMatrixConnector) NewUserIntent(_ context.Context, userID id.UserID, _ string) (bridgev2.MatrixAPI, string, error) {
	return &RelayMatrixAPI{
		conn:         c,
		mxid:         userID,
		doublePuppet: true,
	}, "", nil
}

func (c *RelayMatrixConnector) SendBridgeStatus(_ context.Context, _ *status.BridgeState) error {
	return nil
}

func (c *RelayMatrixConnector) SendMessageStatus(_ context.Context, _ *bridgev2.MessageStatus, _ *bridgev2.MessageStatusEventInfo) {
}

func (c *RelayMatrixConnector) GenerateContentURI(_ context.Context, mediaID networkid.MediaID) (id.ContentURIString, error) {
	return id.ContentURIString(fmt.Sprintf("mxc://%s/%s", ServerName, mediaID)), nil
}

func (c *RelayMatrixConnector) ParseContentURI(_ context.Context, contentURI id.ContentURIString) (networkid.MediaID, error) {
	s := strings.TrimPrefix(string(contentURI), "mxc://")
	parts := strings.SplitN(s, "/", 2)
	if len(parts) != 2 {
		return nil, fmt.Errorf("invalid content URI: %s", contentURI)
	}
	return networkid.MediaID(parts[1]), nil
}

func (c *RelayMatrixConnector) GetPowerLevels(_ context.Context, _ id.RoomID) (*event.PowerLevelsEventContent, error) {
	return &event.PowerLevelsEventContent{
		Users: map[id.UserID]int{
			BotUserID: 100,
		},
		UsersDefault:  0,
		EventsDefault: 0,
	}, nil
}

func (c *RelayMatrixConnector) GetMembers(_ context.Context, _ id.RoomID) (map[id.UserID]*event.MemberEventContent, error) {
	return map[id.UserID]*event.MemberEventContent{
		BotUserID: {Membership: event.MembershipJoin, Displayname: "Chatbridge"},
	}, nil
}

func (c *RelayMatrixConnector) GetMemberInfo(_ context.Context, _ id.RoomID, userID id.UserID) (*event.MemberEventContent, error) {
	c.mu.RLock()
	name := c.displayNames[userID]
	c.mu.RUnlock()
	if name == "" {
		name = string(userID)
	}
	return &event.MemberEventContent{
		Membership:  event.MembershipJoin,
		Displayname: name,
	}, nil
}

func (c *RelayMatrixConnector) BatchSend(_ context.Context, _ id.RoomID, req *mautrix.ReqBeeperBatchSend, _ []*bridgev2.MatrixSendExtra) (*mautrix.RespBeeperBatchSend, error) {
	ids := make([]id.EventID, len(req.Events))
	for i := range req.Events {
		ids[i] = genEventID()
	}
	return &mautrix.RespBeeperBatchSend{EventIDs: ids}, nil
}

func (c *RelayMatrixConnector) GenerateDeterministicRoomID(portalKey networkid.PortalKey) id.RoomID {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s", c.Platform, portalKey.Receiver, portalKey.ID)))
	return id.RoomID(fmt.Sprintf("!%s_%s:%s", c.Platform, hex.EncodeToString(sum[:10]), ServerName))
}

func (c *RelayMatrixConnector) GenerateDeterministicEventID(roomID id.RoomID, _ networkid.PortalKey, messageID networkid.MessageID, partID networkid.PartID) id.EventID {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s", roomID, messageID, partID)))
	return id.EventID("$" + base64.RawURLEncoding.EncodeToString(sum[:16]))
}

func (c *RelayMatrixConnector) GenerateReactionEventID(roomID id.RoomID, targetMessage *database.Message, sender networkid.UserID, emojiID networkid.EmojiID) id.EventID {
	sum := sha256.Sum256([]byte(fmt.Sprintf("react:%s:%s:%s:%s", roomID, targetMessage.MXID, sender, emojiID)))
	return id.EventID("$" + base64.RawURLEncoding.EncodeToString(sum[:16]))
}

func (c *RelayMatrixConnector) ServerName() string {
	return ServerName
}

func (c *RelayMatrixConnector) getSenderDisplayName(ctx context.Context, mxid id.UserID) string {
	c.mu.RLock()
	name := c.displayNames[mxid]
	c.mu.RUnlock()
	if name != "" {
		return name
	}
	if c.Bridge != nil {
		if ghost, err := c.Bridge.GetGhostByMXID(ctx, mxid); err == nil && ghost != nil && ghost.Name != "" {
			return ghost.Name
		}
	}
	return string(mxid)
}

// RelayMatrixAPI implements bridgev2.MatrixAPI for a single ghost or user intent.
type RelayMatrixAPI struct {
	conn         *RelayMatrixConnector
	mxid         id.UserID
	doublePuppet bool
}

func (a *RelayMatrixAPI) GetMXID() id.UserID   { return a.mxid }
func (a *RelayMatrixAPI) IsDoublePuppet() bool { return a.doublePuppet }

func (a *RelayMatrixAPI) SendMessage(ctx context.Context, roomID id.RoomID, eventType event.Type, content *event.Content, extra *bridgev2.MatrixSendExtra) (*mautrix.RespSendEvent, error) {
	evtID := genEventID()
	ts := time.Now()
	if extra != nil && !extra.Timestamp.IsZero() {
		ts = extra.Timestamp
	}

	ev := &event.Event{
		Sender:    a.mxid,
		Type:      eventType,
		Timestamp: ts.UnixMilli(),
		ID:        evtID,
		RoomID:    roomID,
		Content:   *content,
	}

	a.conn.mu.Lock()
	if len(a.conn.eventOrder) >= maxCachedEvents {
		evict := a.conn.eventOrder[0]
		a.conn.eventOrder = a.conn.eventOrder[1:]
		delete(a.conn.events, evict)
	}
	a.conn.events[evtID] = ev
	a.conn.eventOrder = append(a.conn.eventOrder, evtID)
	a.conn.mu.Unlock()

	// Forward live m.room.message events from remote users (skip backfill/old messages & self)
	if eventType == event.EventMessage && a.mxid != BotUserID && time.Since(ts) < 60*time.Second {
		go a.conn.Hub.RelayMessage(a.conn, roomID, a.mxid, content)
	}

	return &mautrix.RespSendEvent{EventID: evtID}, nil
}

func (a *RelayMatrixAPI) SendState(_ context.Context, _ id.RoomID, _ event.Type, _ string, _ *event.Content, _ time.Time) (*mautrix.RespSendEvent, error) {
	return &mautrix.RespSendEvent{EventID: genEventID()}, nil
}

func (a *RelayMatrixAPI) MarkRead(_ context.Context, _ id.RoomID, _ id.EventID, _ time.Time) error {
	return nil
}
func (a *RelayMatrixAPI) MarkUnread(_ context.Context, _ id.RoomID, _ bool) error { return nil }
func (a *RelayMatrixAPI) MarkTyping(_ context.Context, _ id.RoomID, _ bridgev2.TypingType, _ time.Duration) error {
	return nil
}

func (a *RelayMatrixAPI) DownloadMedia(_ context.Context, uri id.ContentURIString, _ *event.EncryptedFileInfo) ([]byte, error) {
	return a.conn.Hub.Media.Get(uri)
}

func (a *RelayMatrixAPI) DownloadMediaToFile(ctx context.Context, uri id.ContentURIString, file *event.EncryptedFileInfo, _ bool, callback func(*os.File) error) error {
	data, err := a.DownloadMedia(ctx, uri, file)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "chatbridge-media-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		return err
	}
	return callback(tmp)
}

func (a *RelayMatrixAPI) UploadMedia(_ context.Context, _ id.RoomID, data []byte, _, _ string) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	uri, err := a.conn.Hub.Media.Put(data)
	return uri, nil, err
}

func (a *RelayMatrixAPI) UploadMediaStream(_ context.Context, _ id.RoomID, _ int64, _ bool, cb bridgev2.FileStreamCallback) (id.ContentURIString, *event.EncryptedFileInfo, error) {
	tmp, err := os.CreateTemp("", "chatbridge-upload-*")
	if err != nil {
		return "", nil, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	defer tmp.Close()

	res, err := cb(tmp)
	if err != nil {
		return "", nil, err
	}
	if res != nil && res.ReplacementFile != "" {
		defer os.Remove(res.ReplacementFile)
		data, err := os.ReadFile(res.ReplacementFile)
		if err != nil {
			return "", nil, err
		}
		uri, err := a.conn.Hub.Media.Put(data)
		return uri, nil, err
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		return "", nil, err
	}
	data, err := io.ReadAll(tmp)
	if err != nil {
		return "", nil, err
	}
	uri, err := a.conn.Hub.Media.Put(data)
	return uri, nil, err
}

func (a *RelayMatrixAPI) SetDisplayName(_ context.Context, name string) error {
	a.conn.mu.Lock()
	a.conn.displayNames[a.mxid] = name
	a.conn.mu.Unlock()
	return nil
}

func (a *RelayMatrixAPI) SetAvatarURL(_ context.Context, _ id.ContentURIString) error   { return nil }
func (a *RelayMatrixAPI) SetExtraProfileMeta(_ context.Context, _ any) error            { return nil }
func (a *RelayMatrixAPI) SetProfile(_ context.Context, _ any) error                     { return nil }
func (a *RelayMatrixAPI) CreateRoom(_ context.Context, _ *mautrix.ReqCreateRoom) (id.RoomID, error) {
	buf := make([]byte, 10)
	_, _ = rand.Read(buf)
	return id.RoomID(fmt.Sprintf("!%s_%s:%s", a.conn.Platform, hex.EncodeToString(buf), ServerName)), nil
}
func (a *RelayMatrixAPI) DeleteRoom(_ context.Context, _ id.RoomID, _ bool) error             { return nil }
func (a *RelayMatrixAPI) EnsureJoined(_ context.Context, _ id.RoomID, _ ...bridgev2.EnsureJoinedParams) error {
	return nil
}
func (a *RelayMatrixAPI) EnsureInvited(_ context.Context, _ id.RoomID, _ id.UserID) error { return nil }
func (a *RelayMatrixAPI) TagRoom(_ context.Context, _ id.RoomID, _ event.RoomTag, _ bool) error {
	return nil
}
func (a *RelayMatrixAPI) MuteRoom(_ context.Context, _ id.RoomID, _ time.Time) error { return nil }

func (a *RelayMatrixAPI) GetEvent(_ context.Context, _ id.RoomID, eventID id.EventID) (*event.Event, error) {
	a.conn.mu.RLock()
	ev := a.conn.events[eventID]
	a.conn.mu.RUnlock()
	if ev == nil {
		return nil, fmt.Errorf("event not found: %s", eventID)
	}
	return ev, nil
}

func formatRelayedContent(senderName, sourceLabel string, orig *event.Content, redact bool) *event.MessageEventContent {
	nameWithSource := senderName
	if sourceLabel != "" {
		nameWithSource = fmt.Sprintf("%s (%s)", senderName, sourceLabel)
	}

	var srcMsg event.MessageEventContent
	if parsed, ok := orig.Parsed.(*event.MessageEventContent); ok && parsed != nil {
		srcMsg = *parsed
	} else {
		_ = orig.ParseRaw(event.EventMessage)
		if parsed, ok := orig.Parsed.(*event.MessageEventContent); ok && parsed != nil {
			srcMsg = *parsed
		}
	}

	if redact {
		return &event.MessageEventContent{
			MsgType:       event.MsgText,
			Body:          fmt.Sprintf("%s sent a message.", nameWithSource),
			Format:        event.FormatHTML,
			FormattedBody: fmt.Sprintf("<b>%s</b> sent a message.", html.EscapeString(nameWithSource)),
		}
	}

	if srcMsg.MsgType == "" {
		srcMsg.MsgType = event.MsgText
	}

	if srcMsg.FormattedBody != "" {
		srcMsg.Format = event.FormatHTML
		srcMsg.FormattedBody = fmt.Sprintf("<b>%s:</b> %s", html.EscapeString(nameWithSource), srcMsg.FormattedBody)
		if srcMsg.Body != "" {
			srcMsg.Body = fmt.Sprintf("%s: %s", nameWithSource, srcMsg.Body)
		}
	} else if srcMsg.Body != "" {
		rawBody := srcMsg.Body
		srcMsg.Body = fmt.Sprintf("%s: %s", nameWithSource, rawBody)
		srcMsg.Format = event.FormatHTML
		srcMsg.FormattedBody = fmt.Sprintf("<b>%s:</b> %s", html.EscapeString(nameWithSource), html.EscapeString(rawBody))
	}

	return &srcMsg
}
