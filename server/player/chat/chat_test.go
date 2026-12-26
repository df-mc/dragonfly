package chat

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

type leavingSubscriber struct{ chat *Chat }

func (leavingSubscriber) UUID() uuid.UUID  { return uuid.Nil }
func (s leavingSubscriber) Message(...any) { s.chat.Unsubscribe(s) }

// TestSubscriberMayUnsubscribeWhenMessaged covers a Subscriber calling back
// into the Chat that is messaging it.
func TestSubscriberMayUnsubscribeWhenMessaged(t *testing.T) {
	for name, write := range map[string]func(*Chat){
		"WriteString": func(c *Chat) { _, _ = c.WriteString("") },
		"Writet":      func(c *Chat) { c.Writet(MessageJoin, "") },
	} {
		t.Run(name, func(t *testing.T) {
			c := New()
			s := leavingSubscriber{chat: c}
			c.Subscribe(s)

			done := make(chan struct{})
			go func() {
				write(c)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("chat deadlocked")
			}
			if c.Subscribed(s) {
				t.Fatal("subscriber is still subscribed")
			}
		})
	}
}
