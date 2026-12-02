package main

import (
	"context"
	"net/http"
)

// contextBackground and httpListenAndServe are thin indirections so the command
// file reads cleanly and tests can swap them if needed.
func contextBackground() context.Context { return context.Background() }

func httpListenAndServe(addr string, h http.Handler) error {
	return http.ListenAndServe(addr, h)
}
