package events

import (
	"encoding/json"
	"sync"
	"time"
)

type Event struct {
	Type    string `json:"type"`
	Topic   string `json:"topic"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
	At      int64  `json:"at"`
}

type Bus struct {
	mu   sync.RWMutex
	subs map[chan []byte]struct{}
}

func NewBus() *Bus {
	return &Bus{subs: make(map[chan []byte]struct{})}
}

func (b *Bus) Subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			close(ch)
			b.mu.Unlock()
		})
	}
}

func (b *Bus) Publish(ev Event) {
	if ev.At == 0 {
		ev.At = time.Now().Unix()
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	b.mu.RLock()
	for ch := range b.subs {
		select {
		case ch <- raw:
		default:
		}
	}
	b.mu.RUnlock()
}
