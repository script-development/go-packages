// Package flushing tells whether a flush can reach the connection, before anything is sent.
package flushing

import "net/http"

// Prober is a writer that answers for the writers beneath it, where a FlushError alone would claim
// a flush it can't do.
type Prober interface {
	CanFlush() bool
}

// Supported walks w as http.ResponseController's Flush does, and flushes nothing. A writer outside
// this module that has FlushError or Flush is taken at its word.
func Supported(w http.ResponseWriter) bool {
	for {
		switch t := w.(type) {
		case Prober:
			return t.CanFlush()
		case interface{ FlushError() error }, http.Flusher:
			return true
		case interface{ Unwrap() http.ResponseWriter }:
			w = t.Unwrap()
		default:
			return false
		}
	}
}
