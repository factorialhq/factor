package mail

import (
	"context"
	"log"
)

// Log writes emails to the server log instead of sending them, for dev and servers without RESEND_API_KEY. Each send
// fails for good, so nothing shows as sent that never reached an inbox.
type Log struct{}

func (Log) Send(_ context.Context, msg Message) (string, error) {
	if msg.Sensitive {
		return "", &SendError{Permanent: true, Msg: "No email provider (RESEND_API_KEY): not sent, and not logged since it holds credentials."}
	}
	log.Printf("mail: logged, not sent, to %s: %s\n%s", msg.To, msg.Subject, msg.Text)
	return "", &SendError{Permanent: true, Msg: "No email provider (RESEND_API_KEY): written to the server log, not emailed."}
}

var _ Mailer = Log{}
