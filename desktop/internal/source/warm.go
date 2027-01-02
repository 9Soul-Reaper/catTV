package source

import (
	"context"
	"time"
)

// WarmConnections primes DNS, TCP and TLS (or HTTP/2) connections for every
// enabled catalogue shortly after launch. Without it the first search after
// opening the app pays a fresh handshake for every source at once, which can
// exceed the whole search window on cold networks. It waits for any startup
// sync to finish, then queries one popular title per source in parallel and
// discards failures (warming is best-effort and never trips circuit breakers).
func (m *Manager) WarmConnections() {
	if m == nil || m.st == nil {
		return
	}
	go func() {
		for i := 0; i < 24; i++ {
			m.presetMu.Lock()
			running := m.presetRunning
			m.presetMu.Unlock()
			if !running {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		// Let the home screen paint its first frame before touching the network.
		time.Sleep(1200 * time.Millisecond)
		if m.st.Settings().SearchTimeoutMs <= 0 {
			return
		}
		m.mu.RLock()
		entries := append([]*entry(nil), m.entries...)
		m.mu.RUnlock()
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		for _, e := range entries {
			if e.cfg.Kind != "cms" || !e.cfg.Enabled || !e.cfg.Searchable || e.isDown() {
				continue
			}
			go func(e *entry) {
				if !m.acquire(ctx) {
					return
				}
				defer m.release()
				cctx, c := context.WithTimeout(ctx, 4500*time.Millisecond)
				defer c()
				start := time.Now()
				items, err := e.adapter.Search(cctx, "庆余年")
				if err != nil {
					return
				}
				lat := time.Since(start).Milliseconds()
				e.setStatus(nil, lat)
				if len(items) > 0 {
					m.rememberAgg(sanitizeItems(items))
				}
			}(e)
		}
	}()
}
