package mail

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// Fake keeps what it was sent, for tests. Fail, when set, decides whether a send fails.
type Fake struct {
	mu   sync.Mutex
	sent []Message
	Fail func(Message) error
}

func (f *Fake) Send(_ context.Context, msg Message) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Fail != nil {
		if err := f.Fail(msg); err != nil {
			return "", err
		}
	}
	f.sent = append(f.sent, msg)
	return "fake-" + uuid.NewString(), nil
}

func (f *Fake) Sent() []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Message(nil), f.sent...)
}

var _ Mailer = (*Fake)(nil)
