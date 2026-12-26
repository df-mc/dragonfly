package chat

import (
	"github.com/google/uuid"
	"maps"
	"slices"
	"sync"
)

// Global represents a global chat. Players will write in this chat by default
// when they send any message in the chat.
var Global = New()

// Chat represents the in-game chat. Messages may be written to it to send a
// message to all subscribers.
// Methods on Chat may be called from multiple goroutines concurrently. Chat
// implements the io.Writer and io.StringWriter interfaces. fmt.Fprintf and
// fmt.Fprint may be used to write formatted messages to the chat.
type Chat struct {
	sendMu sync.Mutex // Held while sending a message. Locked before m.

	m           sync.Mutex // Guards subscribers. Not held while calling a Subscriber.
	subscribers map[uuid.UUID]Subscriber
}

// New returns a new chat.
func New() *Chat {
	return &Chat{subscribers: map[uuid.UUID]Subscriber{}}
}

// Write writes the byte slice p as a string to the chat. It is equivalent to
// calling Chat.WriteString(string(p)).
func (chat *Chat) Write(p []byte) (n int, err error) {
	return chat.WriteString(string(p))
}

// WriteString writes a string s to the chat.
func (chat *Chat) WriteString(s string) (n int, err error) {
	chat.sendMu.Lock()
	defer chat.sendMu.Unlock()
	for _, subscriber := range chat.snapshot() {
		subscriber.Message(s)
	}
	return len(s), nil
}

// Writet writes a Translation message to a Chat, parameterising the message
// using the arguments passed. Messages are translated according to the locale
// of subscribers if they implement Translator. Subscribers that do not
// implement Translator have the fallback message sent.
func (chat *Chat) Writet(t Translation, a ...any) {
	chat.sendMu.Lock()
	defer chat.sendMu.Unlock()
	for _, subscriber := range chat.snapshot() {
		if translator, ok := subscriber.(Translator); ok {
			translator.Messaget(t, a...)
			continue
		}
		subscriber.Message(t.F(a...).String())
	}
}

// snapshot returns the current subscribers, so that they can be sent messages
// without holding chat.m.
func (chat *Chat) snapshot() []Subscriber {
	chat.m.Lock()
	defer chat.m.Unlock()
	return slices.Collect(maps.Values(chat.subscribers))
}

// Subscribe adds a subscriber to the chat, sending it every message written to
// the chat. In order to remove it again, use Chat.Unsubscribe().
func (chat *Chat) Subscribe(s Subscriber) {
	id := s.UUID()
	chat.m.Lock()
	defer chat.m.Unlock()
	chat.subscribers[id] = s
}

// Subscribed checks if a subscriber is currently subscribed to the chat.
func (chat *Chat) Subscribed(s Subscriber) bool {
	id := s.UUID()
	chat.m.Lock()
	defer chat.m.Unlock()
	_, ok := chat.subscribers[id]
	return ok
}

// Unsubscribe removes a subscriber from the chat, so that messages written to
// the chat will no longer be sent to it.
func (chat *Chat) Unsubscribe(s Subscriber) {
	id := s.UUID()
	chat.m.Lock()
	defer chat.m.Unlock()
	delete(chat.subscribers, id)
}

// Close closes the chat, removing all subscribers from it.
func (chat *Chat) Close() error {
	chat.m.Lock()
	chat.subscribers = nil
	chat.m.Unlock()
	return nil
}
