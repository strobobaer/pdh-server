package infrastructure

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

// L1: Löst das Schreiben einen Panic aus, wird die Bau-Sperre trotzdem freigegeben.
func TestCreateReleasesLockOnPanic(t *testing.T) {
	h := &Handler{svc: NewService(NewRepository(nil))}
	h.ParentAllowed = func(*http.Request, string) (int, string) { return 0, "" }
	released := false
	h.LockParent = func(*http.Request, string) (func(), int, string) {
		return func() { released = true }, 0, ""
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"L1","type":"plant"}`))
	func() {
		defer func() {
			// Erwartet: Laufzeitfehler aus dem Schreiben (Repository ohne Datenbank).
			r := recover()
			if r == nil {
				t.Error("erwarteter Panic blieb aus")
			} else if _, ok := r.(runtime.Error); !ok {
				t.Errorf("unerwarteter Panic: %v", r)
			}
		}()
		h.Create(httptest.NewRecorder(), req)
	}()
	if !released {
		t.Error("die Sperre wurde nach einem Panic beim Schreiben nicht freigegeben")
	}
}
