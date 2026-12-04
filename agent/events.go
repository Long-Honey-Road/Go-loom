package agent

import (
	"slices"
	"sync"

	"github.com/Long-Honey-Road/Go-loom/tool"
)

type turnEvents struct {
	mu      sync.Mutex
	events  []tool.Event
	sent    int
	drained chan struct{}
	closed  bool
	onEvent func(tool.Event)
}

func (s *turnEvents) emit(event tool.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.events = append(s.events, event)
	if s.onEvent == nil || s.drained != nil {
		return
	}

	s.drained = make(chan struct{})
	defer func() {
		close(s.drained)
		s.drained = nil
	}()
	for s.sent < len(s.events) {
		event := s.events[s.sent]
		s.sent++
		s.deliver(event)
	}
}

func (s *turnEvents) deliver(event tool.Event) {
	// A callback may emit another event while this emitter drains the queue.
	s.mu.Unlock()
	defer s.mu.Lock()
	s.onEvent(event)
}

func (s *turnEvents) snapshot() []tool.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.events)
}

func (s *turnEvents) close() []tool.Event {
	s.mu.Lock()
	s.closed = true
	drained, events := s.drained, s.events
	s.mu.Unlock()
	if drained != nil {
		<-drained
	}
	return events
}
