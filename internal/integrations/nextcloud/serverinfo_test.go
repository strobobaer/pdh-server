package nextcloud

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServerInfo(t *testing.T) {
	status, body := http.StatusOK, `{"ocs":{"data":{"nextcloud":{"system":{"version":"30.0.4.1","freespace":"123456"}},"activeUsers":{"last5minutes":2,"last1hour":5,"last24hours":9}}}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "admin" || p != "geheim" || r.Header.Get("OCS-APIRequest") != "true" {
			t.Errorf("Anmeldung fehlt: %s", r.URL)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewUserClient(srv.URL, "admin", "geheim")
	v, err := c.ServerInfo(context.Background())
	if err != nil || v.Version != "30.0.4.1" || v.FreeSpace == nil || *v.FreeSpace != 123456 || *v.Active24h != 9 {
		t.Fatalf("%+v %v", v, err)
	}
	for code, want := range map[int]error{401: ErrLoginFailed, 404: ErrNoServerInfo} {
		status = code
		if _, err := c.ServerInfo(context.Background()); !errors.Is(err, want) {
			t.Errorf("%d: %v", code, err)
		}
	}
	status, body = 200, `<html>`
	if _, err := c.ServerInfo(context.Background()); err == nil {
		t.Error("HTML akzeptiert")
	}
}
