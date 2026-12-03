// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package location

import (
	"context"
	"errors"
	"sync"

	"github.com/TOSSI-Foundation/Tossi-libs/openapi/models"
)

// Session is one location session, keyed by the LCS correlation ID the AMF
// gave in DetermineLocation (TS 23.273 clause 6.1.2). Uplink LPP and NRPPa
// messages for the session arrive on its channels.
type Session struct {
	CorrelationID string
	AmfInstanceID string
	Supi          string

	ctx    context.Context
	cancel context.CancelCauseFunc
	lpp    chan []byte
	nrppa  chan Nrppa
	// lastUplinkSequence is the sequence number of the UE's last LPP
	// message in this session, -1 before the first (TS 37.355 clause 4.3.2:
	// duplicates are detected per LPP session).
	lastUplinkSequence int
}

// Nrppa is an uplink NRPPa PDU with the NG-RAN node it came from.
type Nrppa struct {
	PDU     []byte
	RanNode *models.GlobalRanNodeId
}

// ErrCancelled is the cause of a session ended by CancelLocation.
var ErrCancelled = errors.New("location cancelled")

// Context ends when the session is cancelled or its deadline passes.
func (s *Session) Context() context.Context { return s.ctx }

// Lpp delivers uplink LPP messages of the UE.
func (s *Session) Lpp() <-chan []byte { return s.lpp }

// Nrppa delivers uplink UE associated NRPPa PDUs.
func (s *Session) Nrppa() <-chan Nrppa { return s.nrppa }

// UeContextID is the ueContextId used towards the AMF: the SUPI when known,
// else the LCS correlation ID (TS 29.518 clause 6.1.3.5.2).
func (s *Session) UeContextID() string {
	if s.Supi != "" {
		return s.Supi
	}
	return s.CorrelationID
}

// inboxDepth bounds the uplink messages queued for a session.
const inboxDepth = 16

// Sessions is the table of ongoing location sessions.
type Sessions struct {
	mu   sync.Mutex
	byID map[string]*Session
}

// NewSessions returns an empty table.
func NewSessions() *Sessions { return &Sessions{byID: map[string]*Session{}} }

// errDuplicate is returned when a correlation ID is already in use.
var errDuplicate = errors.New("LCS correlation ID already in use")

// Open adds a session. parent bounds its lifetime.
func (t *Sessions) Open(parent context.Context, correlationID, amfInstanceID, supi string) (*Session, error) {
	ctx, cancel := context.WithCancelCause(parent)
	s := &Session{
		CorrelationID: correlationID, AmfInstanceID: amfInstanceID, Supi: supi,
		ctx: ctx, cancel: cancel,
		lpp: make(chan []byte, inboxDepth), nrppa: make(chan Nrppa, inboxDepth),
		lastUplinkSequence: -1,
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, dup := t.byID[correlationID]; dup {
		cancel(errDuplicate)
		return nil, errDuplicate
	}
	t.byID[correlationID] = s
	return s, nil
}

// Close ends a session and removes it.
func (t *Sessions) Close(s *Session) {
	t.mu.Lock()
	if t.byID[s.CorrelationID] == s {
		delete(t.byID, s.CorrelationID)
	}
	t.mu.Unlock()
	s.cancel(context.Canceled)
}

// Get returns the session of a correlation ID, or nil.
func (t *Sessions) Get(correlationID string) *Session {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.byID[correlationID]
}

// Cancel ends the session of a correlation ID. It reports whether the
// session existed.
func (t *Sessions) Cancel(correlationID string) bool {
	s := t.Get(correlationID)
	if s == nil {
		return false
	}
	s.cancel(ErrCancelled)
	return true
}

// Len returns the number of open sessions.
func (t *Sessions) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.byID)
}

// deliver queues a message for a session without blocking the AMF. It
// reports false when the queue is full.
func deliver[T any](ch chan T, v T) bool {
	select {
	case ch <- v:
		return true
	default:
		return false
	}
}
