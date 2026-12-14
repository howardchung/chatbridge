package relay

import (
	"context"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"
	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"gopkg.in/yaml.v3"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/bridgev2/bridgeconfig"
	"maunium.net/go/mautrix/bridgev2/commands"
	"maunium.net/go/mautrix/bridgev2/database"
	"maunium.net/go/mautrix/bridgev2/networkid"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"

	discordconn "go.mau.fi/mautrix-discord/pkg/connector"
	"go.mau.fi/mautrix-discord/pkg/discordid"
	metaconn "go.mau.fi/mautrix-meta/pkg/connector"
	signalconn "go.mau.fi/mautrix-signal/pkg/connector"
	"go.mau.fi/mautrix-signal/pkg/signalid"
	"go.mau.fi/mautrix-signal/pkg/signalmeow/types"
)

type RoomSummary struct {
	RoomID   string `json:"roomId"`
	Name     string `json:"name"`
	Source   string `json:"source"`
	Platform string `json:"platform"`
}

type UserSummary struct {
	UserID   string `json:"userId"`
	Name     string `json:"name"`
	Source   string `json:"source"`
	Platform string `json:"platform"`
}

type BridgeEntry struct {
	Platform  string
	Label     string
	Bridge    *bridgev2.Bridge
	Matrix    *RelayMatrixConnector
	Network   bridgev2.NetworkConnector
}

type Hub struct {
	DataDir string
	Log     zerolog.Logger
	State   *PersistentState
	Media   *MediaStore

	mu      sync.RWMutex
	Bridges map[string]*BridgeEntry
}

func NewHub(dataDir, forwardsPath string, log zerolog.Logger) (*Hub, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	st, err := LoadState(forwardsPath)
	if err != nil {
		return nil, err
	}
	st.SetLogger(log)
	media := NewMediaStore(ServerName)
	return &Hub{
		DataDir: dataDir,
		Log:     log,
		State:   st,
		Media:   media,
		Bridges: make(map[string]*BridgeEntry),
	}, nil
}

func (h *Hub) initBridge(platform, label string, netConn bridgev2.NetworkConnector) error {
	// Load the connector's built-in example YAML defaults into its config struct
	if exampleYAML, cfgPtr, _ := netConn.GetConfig(); exampleYAML != "" && cfgPtr != nil {
		if err := yaml.Unmarshal([]byte(exampleYAML), cfgPtr); err != nil {
			h.Log.Warn().Err(err).Str("platform", platform).Msg("Failed to unmarshal default network config")
		}
	}

	dbPath := filepath.Join(h.DataDir, fmt.Sprintf("%s.db", platform))
	dbURI := fmt.Sprintf("file:%s?_txlock=immediate&_foreign_keys=on&_journal_mode=WAL", dbPath)
	db, err := dbutil.NewWithDialect(dbURI, "sqlite3")
	if err != nil {
		return fmt.Errorf("open %s db: %w", platform, err)
	}

	matrixConn := NewRelayMatrixConnector(platform, label, h)
	brCfg := &bridgeconfig.BridgeConfig{
		CommandPrefix: "!" + platform,
		Permissions: bridgeconfig.PermissionConfig{
			"*":               &bridgeconfig.PermissionLevelRelay,
			ServerName:        &bridgeconfig.PermissionLevelUser,
			string(BotUserID): &bridgeconfig.PermissionLevelAdmin,
		},
		Relay: bridgeconfig.RelayConfig{
			Enabled: true,
		},
	}

	brLog := h.Log.With().Str("bridge", platform).Logger()
	br := bridgev2.NewBridge(
		"",
		db,
		brLog,
		brCfg,
		matrixConn,
		netConn,
		commands.NewProcessor,
	)

	h.mu.Lock()
	h.Bridges[platform] = &BridgeEntry{
		Platform: platform,
		Label:    label,
		Bridge:   br,
		Matrix:   matrixConn,
		Network:  netConn,
	}
	h.mu.Unlock()
	return nil
}

func (h *Hub) StartAll(ctx context.Context) error {
	if err := h.initBridge("discord", "Discord", &discordconn.DiscordConnector{}); err != nil {
		return err
	}
	if err := h.initBridge("meta", "Messenger", &metaconn.MetaConnector{}); err != nil {
		return err
	}
	if err := h.initBridge("signal", "Signal", &signalconn.SignalConnector{}); err != nil {
		return err
	}

	for _, name := range []string{"discord", "meta", "signal"} {
		entry := h.Bridges[name]
		if err := entry.Bridge.Start(ctx); err != nil {
			return fmt.Errorf("start %s bridge: %w", name, err)
		}
		h.Log.Info().Str("bridge", name).Msg("Bridge started in-process")
	}

	// Sync Discord guild channels & Signal groups once initial connections settle
	go func() {
		for attempt := 0; attempt < 6; attempt++ {
			time.Sleep(5 * time.Second)
			h.SyncPortals(context.Background())
			if h.discordGuildsSynced() {
				return
			}
		}
	}()

	// Hourly cleanup of old message metadata rows (>24h) so SQLite DBs stay bounded
	go h.pruneMessagesLoop()

	return nil
}

func (h *Hub) pruneMessagesLoop() {
	prune := func() {
		cutoff := time.Now().Add(-24 * time.Hour).UnixNano()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		h.mu.RLock()
		defer h.mu.RUnlock()
		for _, entry := range h.Bridges {
			if _, err := entry.Bridge.DB.Exec(ctx, "DELETE FROM message WHERE timestamp < $1", cutoff); err != nil {
				h.Log.Warn().Err(err).Str("bridge", entry.Platform).Msg("Failed to prune old messages")
			}
		}
	}

	time.Sleep(1 * time.Minute)
	prune()
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		prune()
	}
}

func (h *Hub) discordGuildsSynced() bool {
	h.mu.RLock()
	entry := h.Bridges["discord"]
	h.mu.RUnlock()
	if entry == nil {
		return true
	}
	logins := entry.Bridge.GetAllCachedUserLogins()
	if len(logins) == 0 {
		return true
	}
	for _, login := range logins {
		dc, ok := login.Client.(*discordconn.DiscordClient)
		if !ok || dc == nil || dc.Session == nil || dc.Session.State == nil {
			return false
		}
		dc.Session.State.RLock()
		n := len(dc.Session.State.Guilds)
		dc.Session.State.RUnlock()
		if n == 0 {
			return false
		}
	}
	return true
}

// SyncPortals materializes portals for Discord guild text channels and Signal groups
// that aren't created eagerly by default.
func (h *Hub) SyncPortals(ctx context.Context) {
	// 1. Discord guild text channels
	if entry := h.Bridges["discord"]; entry != nil {
		for _, login := range entry.Bridge.GetAllCachedUserLogins() {
			dc, ok := login.Client.(*discordconn.DiscordClient)
			if !ok || dc == nil || dc.Session == nil || dc.Session.State == nil {
				continue
			}

			dc.Session.State.RLock()
			guilds := make([]*discordgo.Guild, len(dc.Session.State.Guilds))
			copy(guilds, dc.Session.State.Guilds)
			dc.Session.State.RUnlock()

			meta, _ := login.Metadata.(*discordid.UserLoginMetadata)
			var bridged map[string]bool
			bridgedChanged := false
			if meta != nil {
				bridged = make(map[string]bool, len(meta.BridgedGuildIDs)+len(guilds))
				for gid, v := range meta.BridgedGuildIDs {
					bridged[gid] = v
				}
			}

			for _, guild := range guilds {
				if bridged != nil && !bridged[guild.ID] {
					bridged[guild.ID] = true
					bridgedChanged = true
				}
				if err := dc.Session.SubscribeGuild(discordgo.GuildSubscribeData{
					GuildID:    guild.ID,
					Typing:     true,
					Activities: true,
					Threads:    true,
				}); err != nil {
					h.Log.Warn().Err(err).Str("guild_id", guild.ID).Msg("Failed to subscribe to Discord guild")
				}

				channels := guild.Channels
				if len(channels) == 0 {
					if fetched, err := dc.Session.GuildChannels(guild.ID); err == nil {
						channels = fetched
					}
				}
				for _, ch := range channels {
					if ch.Type != discordgo.ChannelTypeGuildText {
						continue
					}
					key := discordid.MakeChannelPortalKey(ch.ID, login.ID, false)
					portal, err := entry.Bridge.GetPortalByKey(ctx, key)
					if err != nil || portal == nil || portal.MXID != "" {
						continue
					}
					if err := portal.CreateMatrixRoom(ctx, login, nil); err != nil {
						h.Log.Warn().Err(err).Str("channel", ch.Name).Msg("Failed to create Discord portal")
					}
				}
			}

			if bridgedChanged && meta != nil {
				meta.BridgedGuildIDs = bridged
				if err := login.Save(ctx); err != nil {
					h.Log.Warn().Err(err).Msg("Failed to save Discord bridged guild IDs")
				} else {
					h.Log.Info().Int("guilds", len(bridged)).Msg("Enabled Discord guild bridging")
				}
			}
		}
	}

	// 2. Signal groups from signalmeow_groups
	if entry := h.Bridges["signal"]; entry != nil {
		logins := entry.Bridge.GetAllCachedUserLogins()
		if len(logins) > 0 {
			login := logins[0]
			rows, err := entry.Bridge.DB.Query(ctx, "SELECT group_identifier FROM signalmeow_groups")
			if err == nil {
				var groupIDs []string
				for rows.Next() {
					var gid string
					if rows.Scan(&gid) == nil && gid != "" {
						groupIDs = append(groupIDs, gid)
					}
				}
				rows.Close()
				for _, gid := range groupIDs {
					key := networkid.PortalKey{
						ID: signalid.MakeGroupPortalID(types.GroupIdentifier(gid)),
					}
					portal, err := entry.Bridge.GetPortalByKey(ctx, key)
					if err != nil || portal == nil || portal.MXID != "" {
						continue
					}
					if err := portal.CreateMatrixRoom(ctx, login, nil); err != nil {
						h.Log.Warn().Err(err).Str("group_id", gid).Msg("Failed to create Signal group portal")
					}
				}
			}
		}
	}
}

func (h *Hub) StopAll() {
	for _, entry := range h.Bridges {
		entry.Bridge.Stop()
	}
}

func (h *Hub) findPortalByStableKey(ctx context.Context, key string) (*BridgeEntry, *bridgev2.Portal) {
	parts := strings.SplitN(key, ":", 2)
	if len(parts) != 2 {
		return nil, nil
	}
	platform, rest := parts[0], parts[1]

	h.mu.RLock()
	entry := h.Bridges[platform]
	h.mu.RUnlock()
	if entry == nil {
		return nil, nil
	}

	portals, err := entry.Bridge.GetAllPortalsWithMXID(ctx)
	if err != nil {
		return nil, nil
	}
	for _, p := range portals {
		if string(p.ID) == rest {
			return entry, p
		}
	}
	return nil, nil
}

func (h *Hub) RelayMessage(sourceConn *RelayMatrixConnector, sourceRoomID id.RoomID, sender id.UserID, orig *event.Content) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	sourcePortal, err := sourceConn.Bridge.GetPortalByMXID(ctx, sourceRoomID)
	if err != nil || sourcePortal == nil {
		return
	}

	sourceKey := fmt.Sprintf("%s:%s", sourceConn.Platform, sourcePortal.ID)
	targetKey := h.State.FindTarget(sourceKey)
	if targetKey == "" {
		return
	}

	targetEntry, targetPortal := h.findPortalByStableKey(ctx, targetKey)
	if targetEntry == nil || targetPortal == nil {
		h.Log.Warn().Str("target_chat", targetKey).Msg("No synced portal found for target chat")
		return
	}

	senderName := sourceConn.getSenderDisplayName(ctx, sender)
	senderKey := string(sender)
	if nativeUID, ok := sourceConn.ParseGhostMXID(sender); ok {
		senderKey = fmt.Sprintf("%s:%s", sourceConn.Platform, nativeUID)
	}
	redact := h.State.ShouldRedactSender(senderKey)

	msgContent := formatRelayedContent(senderName, sourceConn.Label, orig, redact)
	if !redact && sourceConn.Platform == "discord" {
		h.resolveDiscordMentions(ctx, sourceConn, sourcePortal, msgContent)
	}
	evt := &event.Event{
		Sender:    BotUserID,
		Type:      event.EventMessage,
		Timestamp: time.Now().UnixMilli(),
		ID:        genEventID(),
		RoomID:    targetPortal.MXID,
		Content:   event.Content{Parsed: msgContent},
	}

	h.Log.Info().
		Str("from", sourceConn.Label).
		Str("to", targetEntry.Label).
		Str("sender", senderName).
		Msg("Relaying message")

	targetEntry.Bridge.QueueMatrixEvent(ctx, evt)
}

var (
	discordRawUserMentionRe     = regexp.MustCompile(`<@!?(\d{17,20})>`)
	discordHTMLUserMentionRe    = regexp.MustCompile(`&lt;@!?(\d{17,20})&gt;`)
	discordPlainUserMentionRe   = regexp.MustCompile(`@(\d{17,20})\b`)
	discordRawRoleMentionRe     = regexp.MustCompile(`<@&(\d{17,20})>`)
	discordHTMLRoleMentionRe    = regexp.MustCompile(`&lt;@&amp;(\d{17,20})&gt;`)
	discordRawChannelMentionRe  = regexp.MustCompile(`<#(\d{17,20})>`)
	discordHTMLChannelMentionRe = regexp.MustCompile(`&lt;#(\d{17,20})&gt;`)
)

func replaceDiscordMentionsText(
	msg *event.MessageEventContent,
	resolveUser func(id string) string,
	resolveRole func(id string) string,
	resolveChannel func(id string) string,
) {
	if msg == nil {
		return
	}

	replaceSubmatch := func(re *regexp.Regexp, s, prefix string, escape bool, resolve func(string) string) string {
		return re.ReplaceAllStringFunc(s, func(match string) string {
			sub := re.FindStringSubmatch(match)
			if len(sub) < 2 {
				return match
			}
			name := resolve(sub[1])
			if name == "" {
				return match
			}
			if escape {
				name = html.EscapeString(name)
			}
			return prefix + name
		})
	}

	if msg.Body != "" {
		msg.Body = replaceSubmatch(discordRawUserMentionRe, msg.Body, "@", false, resolveUser)
		msg.Body = replaceSubmatch(discordPlainUserMentionRe, msg.Body, "@", false, resolveUser)
		msg.Body = replaceSubmatch(discordRawRoleMentionRe, msg.Body, "@", false, resolveRole)
		msg.Body = replaceSubmatch(discordRawChannelMentionRe, msg.Body, "#", false, resolveChannel)
	}
	if msg.FormattedBody != "" {
		msg.FormattedBody = replaceSubmatch(discordHTMLUserMentionRe, msg.FormattedBody, "@", true, resolveUser)
		msg.FormattedBody = replaceSubmatch(discordPlainUserMentionRe, msg.FormattedBody, "@", true, resolveUser)
		msg.FormattedBody = replaceSubmatch(discordHTMLRoleMentionRe, msg.FormattedBody, "@", true, resolveRole)
		msg.FormattedBody = replaceSubmatch(discordHTMLChannelMentionRe, msg.FormattedBody, "#", true, resolveChannel)
	}
}

func (h *Hub) resolveDiscordMentions(ctx context.Context, sourceConn *RelayMatrixConnector, sourcePortal *bridgev2.Portal, msg *event.MessageEventContent) {
	if msg == nil || (msg.Body == "" && msg.FormattedBody == "") {
		return
	}

	var guildID string
	if meta, ok := sourcePortal.Metadata.(*discordid.PortalMetadata); ok && meta != nil {
		guildID = meta.GuildID
	}

	var login *bridgev2.UserLogin
	var dc *discordconn.DiscordClient
	if logins := sourceConn.Bridge.GetAllCachedUserLogins(); len(logins) > 0 {
		login = logins[0]
		dc, _ = login.Client.(*discordconn.DiscordClient)
	}

	userCache := make(map[string]string)
	resolveUser := func(uid string) string {
		if name, ok := userCache[uid]; ok {
			return name
		}
		var name string
		ghost, _ := sourceConn.Bridge.GetGhostByID(ctx, discordid.MakeUserID(uid))
		if ghost != nil {
			if ghost.Name == "" && login != nil {
				ghost.UpdateInfoIfNecessary(ctx, login, bridgev2.RemoteEventUnknown)
			}
			name = ghost.Name
		}
		if name == "" && dc != nil && dc.Session != nil {
			if guildID != "" && dc.Session.State != nil {
				if member, err := dc.Session.State.Member(guildID, uid); err == nil && member != nil {
					if member.Nick != "" {
						name = member.Nick
					} else if member.User != nil {
						name = member.User.DisplayName()
					}
				}
			}
			if name == "" {
				if u, err := dc.Session.User(uid); err == nil && u != nil {
					name = u.DisplayName()
				}
			}
		}
		userCache[uid] = name
		return name
	}

	resolveRole := func(rid string) string {
		if guildID == "" || dc == nil || dc.Session == nil || dc.Session.State == nil {
			return ""
		}
		if role, err := dc.Session.State.Role(guildID, rid); err == nil && role != nil {
			return role.Name
		}
		return ""
	}

	resolveChannel := func(cid string) string {
		if dc == nil || dc.Session == nil || dc.Session.State == nil {
			return ""
		}
		if ch, err := dc.Session.State.Channel(cid); err == nil && ch != nil {
			return ch.Name
		}
		return ""
	}

	replaceDiscordMentionsText(msg, resolveUser, resolveRole, resolveChannel)
}

func (h *Hub) ListRooms(ctx context.Context) []RoomSummary {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var rooms []RoomSummary
	for _, entry := range h.Bridges {
		portals, err := entry.Bridge.GetAllPortalsWithMXID(ctx)
		if err != nil {
			continue
		}
		for _, p := range portals {
			if p.RoomType == database.RoomTypeSpace {
				continue
			}
			name := p.Name
			if name == "" {
				name = string(p.ID)
			}
			rooms = append(rooms, RoomSummary{
				RoomID:   fmt.Sprintf("%s:%s", entry.Platform, p.ID),
				Name:     name,
				Source:   entry.Label,
				Platform: entry.Platform,
			})
		}
	}
	sort.Slice(rooms, func(i, j int) bool {
		if rooms[i].Source != rooms[j].Source {
			return rooms[i].Source < rooms[j].Source
		}
		return rooms[i].Name < rooms[j].Name
	})
	return rooms
}

func (h *Hub) ListUsers(ctx context.Context) []UserSummary {
	h.mu.RLock()
	defer h.mu.RUnlock()

	var users []UserSummary
	for _, entry := range h.Bridges {
		rows, err := entry.Bridge.DB.Query(ctx, "SELECT id, name FROM ghost WHERE id != ''")
		if err != nil {
			continue
		}
		for rows.Next() {
			var uid, name string
			if rows.Scan(&uid, &name) == nil && uid != "" {
				if name == "" {
					name = uid
				}
				users = append(users, UserSummary{
					UserID:   fmt.Sprintf("%s:%s", entry.Platform, uid),
					Name:     name,
					Source:   entry.Label,
					Platform: entry.Platform,
				})
			}
		}
		rows.Close()
	}
	sort.Slice(users, func(i, j int) bool {
		if users[i].Source != users[j].Source {
			return users[i].Source < users[j].Source
		}
		return strings.ToLower(users[i].Name) < strings.ToLower(users[j].Name)
	})
	return users
}
