package relay

import (
	"testing"

	"maunium.net/go/mautrix/event"
)

func TestReplaceDiscordMentionsText(t *testing.T) {
	users := map[string]string{
		"123456789012345678": "Alice",
		"987654321098765432": "Bob <Admin>",
	}
	roles := map[string]string{
		"111222333444555666": "Mods",
	}
	channels := map[string]string{
		"222333444555666777": "general",
	}

	msg := &event.MessageEventContent{
		Body: "Carol (Discord): hi @123456789012345678 and <@!987654321098765432> check <#222333444555666777> <@&111222333444555666> unknown @555555555555555555",
		FormattedBody: `<b>Carol (Discord):</b> hi <a href="https://matrix.to/#/@discord_123456789012345678:chatbridge.local">@123456789012345678</a>` +
			` and &lt;@!987654321098765432&gt; check &lt;#222333444555666777&gt; &lt;@&amp;111222333444555666&gt; unknown @555555555555555555`,
	}

	replaceDiscordMentionsText(
		msg,
		func(id string) string { return users[id] },
		func(id string) string { return roles[id] },
		func(id string) string { return channels[id] },
	)

	wantBody := "Carol (Discord): hi @Alice and @Bob <Admin> check #general @Mods unknown @555555555555555555"
	if msg.Body != wantBody {
		t.Errorf("Body mismatch:\n got: %q\nwant: %q", msg.Body, wantBody)
	}

	wantHTML := `<b>Carol (Discord):</b> hi <a href="https://matrix.to/#/@discord_123456789012345678:chatbridge.local">@Alice</a>` +
		` and @Bob &lt;Admin&gt; check #general @Mods unknown @555555555555555555`
	if msg.FormattedBody != wantHTML {
		t.Errorf("FormattedBody mismatch:\n got: %q\nwant: %q", msg.FormattedBody, wantHTML)
	}
}
