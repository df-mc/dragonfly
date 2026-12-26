package chat

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type leavingSubscriber struct{ chat *Chat }

func (leavingSubscriber) UUID() uuid.UUID  { return uuid.Nil }
func (s leavingSubscriber) Message(...any) { s.chat.Unsubscribe(s) }

type countingSubscriber struct{ n int }

func (*countingSubscriber) UUID() uuid.UUID  { return uuid.Nil }
func (s *countingSubscriber) Message(...any) { s.n++ }

// TestMessagesSentOneAtATime covers a Subscriber that is not safe for
// concurrent use while multiple goroutines write to the Chat.
func TestMessagesSentOneAtATime(t *testing.T) {
	c, s := New(), &countingSubscriber{}
	c.Subscribe(s)

	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() { _, _ = c.WriteString("") })
		wg.Go(func() { c.Writet(MessageJoin, "") })
	}
	wg.Wait()
	if s.n != 200 {
		t.Fatalf("subscriber counted %v messages, want 200", s.n)
	}
}

// busySubscriber uses its Chat while its UUID is requested, standing in for one
// that waits on a mutex held by a user of the Chat.
type busySubscriber struct {
	countingSubscriber
	chat *Chat
}

func (s *busySubscriber) UUID() uuid.UUID {
	s.chat.Subscribed(&s.countingSubscriber)
	return uuid.Nil
}

// TestChatUnlockedWhileRequestingUUID covers a Subscriber with an UUID method
// that may block on other users of the Chat.
func TestChatUnlockedWhileRequestingUUID(t *testing.T) {
	c := New()
	s := &busySubscriber{chat: c}
	done := make(chan struct{})
	go func() {
		c.Subscribe(s)
		c.Subscribed(s)
		c.Unsubscribe(s)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("chat deadlocked")
	}
}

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
