package web

import (
	"net/http"
	"sync"
)

// Gleichzeitige Datei-Uploads der App: jeder liegt ganz im Speicher (bis 20 MB samt Bildaufbereitung).
const (
	appUploadsTotal     = 4
	appUploadsPerDevice = 2
	appUploadRetry      = "5"
)

type uploadSlots struct {
	mu    sync.Mutex
	total int
	per   map[string]int
}

var appUploads = &uploadSlots{per: map[string]int{}}

// take belegt einen Platz. status != 0: keiner frei (429 = dieses Gerät, 503 = der Server).
func (s *uploadSlots) take(device string) (release func(), status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.per[device] >= appUploadsPerDevice:
		return nil, http.StatusTooManyRequests
	case s.total >= appUploadsTotal:
		return nil, http.StatusServiceUnavailable
	}
	s.total++
	s.per[device]++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.total--
		if s.per[device]--; s.per[device] <= 0 {
			delete(s.per, device)
		}
	}, 0
}
