package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

const RESEND_API_URL = "https://api.resend.com"

// RESEND_TIMEOUT bounds one send, so a hung provider can't hold the sender (or a deploy waiting on it) for long
const RESEND_TIMEOUT = 10 * time.Second

// Resend sends through the Resend HTTP API (resend.com/docs/api-reference/emails/send-email).
type Resend struct {
	ApiKey  string
	From    string
	ReplyTo string
	// BaseUrl is RESEND_API_URL unless a test points it elsewhere
	BaseUrl string
	Client  *http.Client
}

func NewResend(api_key string, from string, reply_to string) *Resend {
	return &Resend{
		ApiKey:  api_key,
		From:    from,
		ReplyTo: reply_to,
		BaseUrl: RESEND_API_URL,
		Client:  &http.Client{Timeout: RESEND_TIMEOUT},
	}
}

type resendTag struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type resendEmail struct {
	From    string      `json:"from"`
	To      []string    `json:"to"`
	ReplyTo string      `json:"reply_to,omitempty"`
	Subject string      `json:"subject"`
	HTML    string      `json:"html"`
	Text    string      `json:"text"`
	Tags    []resendTag `json:"tags,omitempty"`
}

type resendError struct {
	Name    string `json:"name"`
	Message string `json:"message"`
}

func (r *Resend) Send(ctx context.Context, msg Message) (string, error) {
	email := resendEmail{
		From:    r.From,
		To:      []string{msg.To},
		ReplyTo: r.ReplyTo,
		Subject: msg.Subject,
		HTML:    msg.HTML,
		Text:    msg.Text,
	}
	if msg.Tag != "" {
		email.Tags = []resendTag{{Name: "kind", Value: msg.Tag}}
	}
	body, err := json.Marshal(email)
	if err != nil {
		return "", &SendError{Permanent: true, Msg: "encoding email: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.BaseUrl+"/emails", bytes.NewReader(body))
	if err != nil {
		return "", &SendError{Permanent: true, Msg: "building request: " + err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+r.ApiKey)
	req.Header.Set("Content-Type", "application/json")
	if msg.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", msg.IdempotencyKey)
	}
	res, err := r.Client.Do(req)
	if err != nil {
		return "", &SendError{Msg: "sending: " + err.Error()}
	}
	defer res.Body.Close()
	res_body, _ := io.ReadAll(io.LimitReader(res.Body, 64*1024))
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		var sent struct {
			Id string `json:"id"`
		}
		if err := json.Unmarshal(res_body, &sent); err != nil || sent.Id == "" {
			// it went out, there's just no id to record
			return "unknown", nil
		}
		return sent.Id, nil
	}
	return "", resendSendError(res, res_body)
}

/*
resendSendError sorts a refusal (resend.com/docs/api-reference/errors):
  - 400 and 422 are the message itself (a bad address, a missing field): sending again fails the same way.
  - Anything else is retried with the sender's backoff, and counts: 401 and 403 are a bad key or an unverified From
    domain, 409 the same idempotency key sent twice at once (or with a message that changed since, e.g. the user was
    renamed), 429 a rate limit or quota, and 5xx Resend itself. Fixing the key or the domain sends what's waiting,
    but an invite doesn't wait on a broken setup forever. Sends are paced under the rate limit, so a 429 is rare.
*/
func resendSendError(res *http.Response, body []byte) *SendError {
	var parsed resendError
	_ = json.Unmarshal(body, &parsed)
	msg := strings.TrimSpace(parsed.Name + ": " + parsed.Message)
	if parsed.Name == "" && parsed.Message == "" {
		msg = strings.TrimSpace(string(body))
	}
	permanent := res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusUnprocessableEntity
	return &SendError{Status: res.StatusCode, Permanent: permanent, Msg: msg}
}

var _ Mailer = (*Resend)(nil)
