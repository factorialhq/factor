package web

import (
	"context"
	"net/http"
	"time"

	"github.com/starfederation/datastar-go/datastar"
)

// RequestContext is one request as a handler sees it. S is the app's session type.
type RequestContext[S any] struct {
	ResponseWriter http.ResponseWriter
	Request        *http.Request
	Ctx            context.Context
	Session        S
	Sse            *datastar.ServerSentEventGenerator
	LocalDev       bool
	// when the request began, before it read anything. Zero when its middleware doesn't say.
	Started time.Time
}
