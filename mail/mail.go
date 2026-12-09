/*
Package mail sends email behind one interface, Mailer: Resend over its HTTP API when there's a key, otherwise Log,
which writes to the server log and fails each send so nothing shows as sent that never left. Fake keeps what it was
sent, for tests. A failed send is a *SendError saying whether it's worth retrying.
*/
package mail

import (
	"context"
	"errors"
	"fmt"
)

type Message struct {
	To      string
	Subject string
	HTML    string
	Text    string
	// IdempotencyKey makes a retried send of the same message go out once, e.g. after a send that timed out had
	// already reached the provider
	IdempotencyKey string
	// Tag names the kind of email (user_invite), shown in the provider's dashboard
	Tag string
	// Sensitive is a message holding credentials (a sign-in link): Log fails it without writing it out
	Sensitive bool
}

type Mailer interface {
	// Send hands msg to the provider and returns its id for it. A failure is a *SendError.
	Send(ctx context.Context, msg Message) (string, error)
}

// SendError says whether a failed send is worth retrying.
type SendError struct {
	Status int
	// the provider refused the message itself (a bad address): sending it again fails the same way
	Permanent bool
	Msg       string
}

func (e *SendError) Error() string {
	if e.Status == 0 {
		return e.Msg
	}
	return fmt.Sprintf("%d: %s", e.Status, e.Msg)
}

// AsSendError is err as a *SendError, a retryable one when it's anything else.
func AsSendError(err error) *SendError {
	var send_err *SendError
	if errors.As(err, &send_err) {
		return send_err
	}
	return &SendError{Msg: err.Error()}
}

// Config is how to send. Without ResendApiKey emails are only logged.
type Config struct {
	// a Resend key with sending access
	ResendApiKey string
	// the From address. Its domain must be verified in Resend.
	From    string
	ReplyTo string
}

// New picks Resend when there's a key, and the log otherwise.
func New(cfg Config) Mailer {
	if cfg.ResendApiKey == "" {
		return Log{}
	}
	return NewResend(cfg.ResendApiKey, cfg.From, cfg.ReplyTo)
}
