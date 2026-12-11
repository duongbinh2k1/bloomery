// Package events defines the event Sink plugin interface (DESIGN §21).
//
// The server's dispatcher reads the transactional outbox, turns each row
// into a CloudEvents 1.0 event and hands it to every configured sink whose
// filter matches. A sink makes one delivery attempt per call; the
// dispatcher records attempts and retries with backoff.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/duongbinh2k1/bloomery/pkg/plugin"
)

// SpecVersion is the CloudEvents version Bloomery emits.
const SpecVersion = "1.0"

// Event is a CloudEvents 1.0 event (structured JSON mode).
type Event struct {
	// ID is unique per Source; redeliveries keep it, so receivers can dedupe.
	ID      string
	Source  string
	Type    string
	Subject string
	Time    time.Time
	// Data is a JSON value.
	Data json.RawMessage
}

type wire struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Subject         string          `json:"subject,omitempty"`
	Time            string          `json:"time"`
	DataContentType string          `json:"datacontenttype"`
	Data            json.RawMessage `json:"data"`
}

// MarshalJSON writes the structured CloudEvents form.
func (e Event) MarshalJSON() ([]byte, error) {
	data := e.Data
	if len(data) == 0 {
		data = json.RawMessage("null")
	}
	return json.Marshal(wire{SpecVersion: SpecVersion, ID: e.ID, Source: e.Source, Type: e.Type, Subject: e.Subject,
		Time: e.Time.UTC().Format(time.RFC3339Nano), DataContentType: "application/json", Data: data})
}

// UnmarshalJSON reads the structured CloudEvents form.
func (e *Event) UnmarshalJSON(b []byte) error {
	var w wire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	if w.SpecVersion != SpecVersion {
		return fmt.Errorf("cloudevents: specversion %q, want %q", w.SpecVersion, SpecVersion)
	}
	t, err := time.Parse(time.RFC3339Nano, w.Time)
	if err != nil {
		return fmt.Errorf("cloudevents: time: %w", err)
	}
	*e = Event{ID: w.ID, Source: w.Source, Type: w.Type, Subject: w.Subject, Time: t, Data: w.Data}
	return nil
}

// Info describes a sink.
type Info struct {
	Name string `json:"name"`
}

// ErrPermanent marks a delivery that retrying cannot fix (for example the
// receiver answered 4xx other than 408/429). Wrap it; the dispatcher stops
// retrying that delivery.
var ErrPermanent = errors.New("events: permanent delivery failure")

// Sink delivers events somewhere.
type Sink interface {
	Info() Info
	// Deliver makes one attempt. deliveryID identifies the attempt series
	// (stable across retries). A nil error means the event was accepted.
	Deliver(ctx context.Context, deliveryID string, e Event) error
}

// Builtins is the registry of builtin sinks.
var Builtins = plugin.NewRegistry[Sink]("events")

// Matches reports whether typ matches one of patterns, which use path.Match
// syntax ("dev.bloomery.run.*"). No patterns match everything.
func Matches(patterns []string, typ string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if ok, err := path.Match(p, typ); err == nil && ok {
			return true
		}
	}
	return false
}
