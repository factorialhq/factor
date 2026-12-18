package billing

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/factorialhq/factor/jobqueue"
	"github.com/factorialhq/factor/pgtx"
	"github.com/factorialhq/factor/psql"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

const signingSecret = "whsec_test"

// queued is a fake Enqueue that records the jobs, and whether each one's event was in its session's transaction
type queued struct {
	mu   sync.Mutex
	jobs []jobqueue.Job
	fail error
}

func (q *queued) enqueue(t *testing.T) Enqueue {
	return func(session psql.Session, jobs ...jobqueue.Job) (int64, error) {
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.fail != nil {
			return 0, q.fail
		}
		for _, job := range jobs {
			// the event isn't committed yet: seeing it means the job is queued in the transaction that stored it
			var count int
			if err := session.Querier().QueryRow(session.Context(), "select count(*) from billing_events where id = $1", job.SubjectId).Scan(&count); err != nil || count != 1 {
				t.Errorf("want job %+v's event visible in its transaction, got %d %v", job, count, err)
			}
		}
		q.jobs = append(q.jobs, jobs...)
		return int64(len(jobs)), nil
	}
}

func (q *queued) all() []jobqueue.Job {
	q.mu.Lock()
	defer q.mu.Unlock()
	return slices.Clone(q.jobs)
}

// webhookHandler is WebhookHandler on the test database, queueing into q
func webhookHandler(t *testing.T, q *queued) http.Handler {
	t.Helper()
	if testPool == nil {
		t.Skip("DATABASE_URL isn't set")
	}
	return must(WebhookHandler(testPool, Postgres{}, q.enqueue(t), signingSecret))(t)
}

// stripeEvent is an event's JSON as Stripe sends it, with a fresh id
func stripeEvent(eventType stripe.EventType) (string, []byte) {
	id := "evt_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	return id, fmt.Appendf(nil, `{"id": %q, "object": "event", "type": %q, "api_version": %q, "created": %d, "data": {"object": {"id": "cs_1"}}}`,
		id, eventType, stripe.APIVersion, time.Now().Unix())
}

// deliver posts body to h signed with secret at signedAt, as Stripe does
func deliver(h http.Handler, body []byte, secret string, signedAt time.Time) *httptest.ResponseRecorder {
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: body, Secret: secret, Timestamp: signedAt})
	r := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(body))
	r.Header.Set("Stripe-Signature", signed.Header)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// storedEvents is how many billing_events rows Stripe's event id has, committed
func storedEvents(t *testing.T, stripeEventId string) int {
	t.Helper()
	var count int
	noErr(t, testPool.QueryRow(t.Context(), "select count(*) from billing_events where stripe_event_id = $1", stripeEventId).Scan(&count))
	return count
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("want %d, got %d %s", status, w.Code, w.Body.String())
	}
}

// a signed event of a listed type is stored and its job queued, once however often Stripe delivers it
func TestWebhookStoresAndQueues(t *testing.T) {
	t.Parallel()
	q := &queued{}
	h := webhookHandler(t, q)
	id, body := stripeEvent(stripe.EventTypeCheckoutSessionCompleted)

	wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
	var stored struct {
		id     uuid.UUID
		typ    string
		status EventStatus
	}
	noErr(t, testPool.QueryRow(t.Context(), "select id, type, status from billing_events where stripe_event_id = $1", id).
		Scan(&stored.id, &stored.typ, &stored.status))
	if stored.typ != "checkout.session.completed" || stored.status != EventReceived {
		t.Fatalf("got %+v", stored)
	}
	want := []jobqueue.Job{{Kind: EventJobKind, SubjectId: stored.id, DedupeKey: id}}
	if got := q.all(); len(got) != 1 || got[0] != want[0] {
		t.Fatalf("want %+v queued, got %+v", want, got)
	}

	// a duplicate delivery: answered, nothing stored or queued again
	wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
	if n := storedEvents(t, id); n != 1 {
		t.Fatalf("want the event stored once, got %d", n)
	}
	if got := q.all(); len(got) != 1 {
		t.Fatalf("want a redelivery to queue nothing, got %+v", got)
	}
}

// a signature that doesn't check out, or is too old, is refused with 400 and stores nothing
func TestWebhookRefusesBadSignatures(t *testing.T) {
	t.Parallel()
	q := &queued{}
	h := webhookHandler(t, q)
	id, body := stripeEvent(stripe.EventTypeInvoicePaid)
	post := func(body []byte, signature string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/webhooks/stripe", bytes.NewReader(body))
		if signature != "" {
			r.Header.Set("Stripe-Signature", signature)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	wantStatus(t, deliver(h, body, "whsec_other", time.Now()), http.StatusBadRequest)
	// stale: signed with the right secret, but past the default tolerance (a replay)
	wantStatus(t, deliver(h, body, signingSecret, time.Now().Add(-webhook.DefaultTolerance-time.Minute)), http.StatusBadRequest)
	wantStatus(t, post(body, ""), http.StatusBadRequest)
	// signed, then changed
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: body, Secret: signingSecret})
	wantStatus(t, post(bytes.Replace(body, []byte("cs_1"), []byte("cs_2"), 1), signed.Header), http.StatusBadRequest)

	if n := storedEvents(t, id); n != 0 {
		t.Fatalf("want a bad signature to store nothing, got %d", n)
	}
	if got := q.all(); len(got) != 0 {
		t.Fatalf("want a bad signature to queue nothing, got %+v", got)
	}
}

// an event of a type outside WebhookEventTypes is answered 200 and dropped
func TestWebhookIgnoresUnknownTypes(t *testing.T) {
	t.Parallel()
	q := &queued{}
	h := webhookHandler(t, q)
	id, body := stripeEvent(stripe.EventTypeCustomerCreated)

	wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
	if n := storedEvents(t, id); n != 0 {
		t.Fatalf("want an unknown type not stored, got %d", n)
	}
	if got := q.all(); len(got) != 0 {
		t.Fatalf("want an unknown type not queued, got %+v", got)
	}
}

// our own failure is a 500, so Stripe retries, and rolls back the stored event with the job
func TestWebhookOwnFailure(t *testing.T) {
	t.Parallel()
	q := &queued{fail: errors.New("queue down")}
	h := webhookHandler(t, q)
	id, body := stripeEvent(stripe.EventTypeCustomerSubscriptionUpdated)

	wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusInternalServerError)
	if n := storedEvents(t, id); n != 0 {
		t.Fatalf("want the event rolled back with its job, got %d", n)
	}

	// Stripe's retry, once the queue is back, stores and queues it
	q.mu.Lock()
	q.fail = nil
	q.mu.Unlock()
	wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
	if n, got := storedEvents(t, id), q.all(); n != 1 || len(got) != 1 {
		t.Fatalf("want the retry stored and queued, got %d %+v", n, got)
	}
}

// a body over MaxWebhookBody is refused before it's read whole; only POST is taken; the secret is required
func TestWebhookRequest(t *testing.T) {
	t.Parallel()
	h := webhookHandler(t, &queued{})

	wantStatus(t, deliver(h, bytes.Repeat([]byte("x"), MaxWebhookBody+1), signingSecret, time.Now()), http.StatusRequestEntityTooLarge)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/webhooks/stripe", nil))
	wantStatus(t, w, http.StatusMethodNotAllowed)
	if _, err := WebhookHandler(testPool, Postgres{}, (&queued{}).enqueue(t), ""); err == nil {
		t.Fatal("want an empty signing secret refused")
	}
}

// a delayed payment's outcome, days after Checkout completed unpaid, is stored and queued
func TestWebhookDelayedPayment(t *testing.T) {
	t.Parallel()
	q := &queued{}
	h := webhookHandler(t, q)
	for _, eventType := range []stripe.EventType{"checkout.session.async_payment_succeeded", "checkout.session.async_payment_failed"} {
		id, body := stripeEvent(eventType)
		wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
		if n := storedEvents(t, id); n != 1 {
			t.Errorf("%s: want it stored, got %d", eventType, n)
		}
	}
	if got := q.all(); len(got) != 2 {
		t.Fatalf("want both queued, got %+v", got)
	}
}

// an event whose processing failed is queued again when Stripe resends it, once, under a key the queue hasn't seen
func TestWebhookResendAfterFailure(t *testing.T) {
	t.Parallel()
	q := &queued{}
	h := webhookHandler(t, q)
	id, body := stripeEvent(stripe.EventTypeInvoicePaid)
	mark := func(status EventStatus, message string) {
		t.Helper()
		_, err := pgtx.Run(t.Context(), testPool, true, func(tx pgx.Tx) (struct{}, error) {
			return struct{}{}, Postgres{}.MarkEvent(txSession{t.Context(), tx}, id, status, message)
		})
		noErr(t, err)
	}

	wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
	mark(EventFailed, "a bug")
	for range 2 {
		wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
	}
	got := q.all()
	if len(got) != 2 || got[1].SubjectId != got[0].SubjectId || got[1].DedupeKey == got[0].DedupeKey {
		t.Fatalf("want one more job for the event, with another key, got %+v", got)
	}

	mark(EventProcessed, "")
	wantStatus(t, deliver(h, body, signingSecret, time.Now()), http.StatusOK)
	if got := q.all(); len(got) != 2 {
		t.Fatalf("want a processed event not queued again, got %+v", got)
	}
}
