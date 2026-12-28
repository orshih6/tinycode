package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Providers are often busy for a few seconds. Without a second try, one such
// moment would stop work of many steps.
var retryWaits = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second}

const longestWait = time.Minute

// tryAgain marks an error that can be gone in a moment.
type tryAgain struct {
	error
	after time.Duration // the provider may say how long to wait
}

func (t tryAgain) Unwrap() error { return t.error }

// Call sends the conversation and returns the model's next message.
// onText, if not nil, gets the text while it is being written.
func (m *Model) Call(ctx context.Context, messages []json.RawMessage, tools []Tool, onText func(string)) (*Reply, error) {
	for attempt := 0; ; attempt++ {
		shown := false
		reply, err := m.callOnce(ctx, messages, tools, func(text string) {
			shown = true
			if onText != nil {
				onText(text)
			}
		})
		var again tryAgain
		// If you have already seen a part of the answer, a second try would print it twice.
		if !errors.As(err, &again) || shown && onText != nil || attempt == len(retryWaits) || ctx.Err() != nil {
			return reply, err
		}
		wait := max(retryWaits[attempt], again.after)
		if wait > longestWait {
			return nil, fmt.Errorf("%w (the provider says: wait %s)", err, wait)
		}
		if m.Note != nil {
			m.Note(fmt.Sprintf("[%v; trying again in %s]", err, wait))
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// temporary says which HTTP errors can go away. A wrong key or an empty account cannot.
func temporary(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func retryAfter(header http.Header) time.Duration {
	seconds, _ := strconv.Atoi(header.Get("Retry-After"))
	return time.Duration(seconds) * time.Second
}
