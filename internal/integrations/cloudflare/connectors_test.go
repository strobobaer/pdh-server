package cloudflare

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestTunnelConnectors(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want []string
	}{
		"niemand":                     {`[]`, nil},
		"einer mit vier Verbindungen": {`[{"id":"A","conns":[{"client_id":"A"},{"client_id":"A"},{"client_id":"a"},{"client_id":"A"}]}]`, []string{"a"}},
		"alter Eintrag getrennt":      {`[{"id":"a","conns":[{"client_id":"a"}]},{"id":"b","conns":[{"client_id":"b","is_pending_reconnect":true}]}]`, []string{"a"}},
		"zwei":                        {`[{"id":"a","conns":[{"client_id":"a"}]},{"id":"b","conns":[{"client_id":"b"}]}]`, []string{"a", "b"}},
		"ohne client_id":              {`[{"id":"a","conns":[{}]}]`, []string{""}},
		"ohne Einzelheiten":           {`[{"id":"a"}]`, []string{""}},
		"ganz ohne Kennung":           {`[{"conns":[{}]},{"id":"b","conns":[{"client_id":"b"}]}]`, []string{"", "b"}},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"success":true,"result":` + c.body + `}`))
		}))
		cl := New("x")
		cl.Base = srv.URL
		if got, err := cl.TunnelConnectors(t.Context(), "acc", "tun"); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q %v", name, got, err)
		}
		srv.Close()
	}
}
