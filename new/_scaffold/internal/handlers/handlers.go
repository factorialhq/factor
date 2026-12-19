// Package handlers is pkg/web's standard API handlers as internal/api's generated registers name them
// (handlers.StdApiGet), with the app's router filling in their path parameters
package handlers

import (
	"github.com/factorialhq/factor/web"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func StdApiGet[S, T any](data_func func(S, []uuid.UUID) []T) web.ApiReadHandlerFunc[S] {
	return web.StdApiGet(web.Std[S]{PathParam: chi.URLParam}, data_func)
}

func StdApiQuery[S, Q, R any](data_func func(S, Q) (R, error)) web.ApiReadHandlerFunc[S] {
	return web.StdApiQuery(data_func)
}

func StdApiCreate[S, T any](data_func func(S, []T) (int64, error)) web.ApiWriteHandlerFunc[S] {
	return web.StdApiCreate(data_func)
}

func StdApiUnstableUpdate[S, T any](data_func func(S, []T) (int64, error)) web.ApiWriteHandlerFunc[S] {
	return web.StdApiUnstableUpdate(data_func)
}

func StdApiDelete[S, T any](data_func func(S, []T) (int64, error)) web.ApiWriteHandlerFunc[S] {
	return web.StdApiDelete(data_func)
}
