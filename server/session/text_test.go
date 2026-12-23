package session

import (
	"bytes"
	"slices"
	"testing"

	"github.com/df-mc/dragonfly/server/player/chat"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"golang.org/x/text/language"
)

type testResolver string

func (r testResolver) Resolve(language.Tag) string {
	return string(r)
}

func TestTranslationPacket(t *testing.T) {
	cases := []struct {
		name             string
		translation      chat.Translation
		args             []any
		textType         byte
		needsTranslation bool
		message          string
		params           []string
	}{
		{
			"server",
			chat.TranslateServer(testResolver("%v, %v, %v..."), 3, ""),
			[]any{"1", "2", "3"},
			packet.TextTypeRaw,
			false,
			"§r1, 2, 3...",
			nil,
		},
		{
			"client",
			chat.Translate(testResolver("%multiplayer.player.joined"), 1, ""),
			[]any{"Temm"},
			packet.TextTypeTranslation,
			true,
			"§r%multiplayer.player.joined",
			[]string{"Temm"},
		},
		{
			"percent",
			chat.TranslateServer(testResolver("Progress: %d%%"), 1, ""),
			[]any{50},
			packet.TextTypeRaw,
			false,
			"§rProgress: 50%",
			nil,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pk := translationPacket(c.translation, language.English, c.args)

			var buf bytes.Buffer
			pk.Marshal(protocol.NewWriter(&buf, 0))

			var decoded packet.Text
			decoded.Marshal(protocol.NewReader(&buf, 0, true))

			if decoded.TextType != c.textType {
				t.Errorf("TextType = %d, want %d", decoded.TextType, c.textType)
			}
			if decoded.NeedsTranslation != c.needsTranslation {
				t.Error("Unexpected NeedsTranslation")
			}
			if decoded.Message != c.message {
				t.Errorf("Message = %q, want %q", decoded.Message, c.message)
			}
			if !slices.Equal(decoded.Parameters, c.params) {
				t.Errorf("Parameters = %q, want %q", decoded.Parameters, c.params)
			}
			if buf.Len() != 0 {
				t.Errorf("%d unread bytes", buf.Len())
			}
		})
	}
}
