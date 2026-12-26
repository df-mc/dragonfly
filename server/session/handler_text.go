package session

import (
	"fmt"
	"github.com/df-mc/dragonfly/server/world"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
	"unicode/utf8"
)

// maxChatLength is the number of characters that the client allows in a chat message.
const maxChatLength = 512

// TextHandler handles the Text packet.
type TextHandler struct{}

// Handle ...
func (TextHandler) Handle(p packet.Packet, s *Session, _ *world.Tx, c Controllable) error {
	pk := p.(*packet.Text)

	if pk.TextType != packet.TextTypeChat {
		return fmt.Errorf("TextType should always be Chat (%v), but got %v", packet.TextTypeChat, pk.TextType)
	}
	if pk.SourceName != s.conn.IdentityData().DisplayName {
		return fmt.Errorf("SourceName must be equal to DisplayName")
	}
	if pk.XUID != s.conn.IdentityData().XUID {
		return fmt.Errorf("XUID must be equal to player's XUID")
	}
	if !utf8.ValidString(pk.Message) {
		return fmt.Errorf("message must be valid UTF-8")
	}
	if n := utf8.RuneCountInString(pk.Message); n > maxChatLength {
		return fmt.Errorf("message can not be longer than %v characters, but got %v", maxChatLength, n)
	}
	c.Chat(pk.Message)
	return nil
}
