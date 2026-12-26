//go:build integration

// Assistent mit Ziel-Spalte (Board per Ziehen): dieselbe Regel wie /work/…/move
// und keine doppelte Buchung bei gleichzeitigen Anfragen.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run CompletionTarget ./internal/web/
package web

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/duedate"
	"pdh/internal/core/users"
)

func (e *workMoveEnv) complete(u *users.User, kind, id, body string) int {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/complete/"+kind+"/"+id, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(duedate.HeaderAnswer, "keep")
	rc := chi.NewRouteContext()
	rc.URLParams.Add("type", kind)
	rc.URLParams.Add("id", id)
	req = withUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rc)), u)
	w := httptest.NewRecorder()
	e.h.CompletionWeb(w, req)
	return w.Code
}

func (e *workMoveEnv) countQ(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *workMoveEnv) cleanTicket(id string) {
	e.t.Cleanup(func() {
		bg := context.Background()
		_, _ = e.pool.Exec(bg, `DELETE FROM ticket_actions WHERE ticket_id = $1::uuid`, id)
		_, _ = e.pool.Exec(bg, `DELETE FROM time_entries WHERE ref_id = $1::uuid`, id)
	})
}

// Ohne work.board_move: über den Assistenten nur eigene Vorgänge in offene Spalten –
// das Bearbeiten-Recht allein (damit öffnet der Assistent) reicht nicht.
func TestCompletionTargetNeedsOwnRecord(t *testing.T) {
	e := newWorkMoveEnv(t)
	body := `{"comment":"Auf Teile gewartet","minutes":15,"target":"pending","wait_until":"2099-01-02"}`

	foreign := e.ticket("Fremd", "open", e.other)
	unassigned := e.ticket("Niemand", "open", "")
	for _, id := range []string{foreign, unassigned} {
		e.cleanTicket(id)
		if code := e.complete(e.workerU, "ticket", id, body); code != http.StatusForbidden {
			t.Fatalf("nicht eigener Vorgang: %d, erwartet 403", code)
		}
		if s := e.status("tickets", id); s != "open" {
			t.Errorf("verschoben trotz Ablehnung: %q", s)
		}
		if n := e.minutes(e.worker, "ticket", id); n != 0 {
			t.Errorf("Zeit gebucht trotz Ablehnung: %d", n)
		}
		if n := e.countQ(`SELECT COUNT(*)::int FROM ticket_actions WHERE ticket_id = $1::uuid`, id); n != 0 {
			t.Errorf("Maßnahme trotz Ablehnung: %d", n)
		}
	}
	mine := e.ticket("Meins", "open", e.worker)
	e.cleanTicket(mine)
	if code := e.complete(e.workerU, "ticket", mine, body); code != http.StatusOK {
		t.Fatalf("eigener: %d", code)
	}
	if s := e.status("tickets", mine); s != "pending" {
		t.Errorf("eigener nicht verschoben: %q", s)
	}
	// mit work.board_move und Bearbeiten-Recht auch fremde
	other := e.ticket("Fremd2", "open", e.other)
	e.cleanTicket(other)
	if code := e.complete(e.bossU, "ticket", other, body); code != http.StatusOK {
		t.Fatalf("mit Recht: %d", code)
	}
	if s := e.status("tickets", other); s != "pending" {
		t.Errorf("mit Recht nicht verschoben: %q", s)
	}
}

// Gleichzeitige Anfragen mit demselben Ziel: genau eine verschiebt und bucht.
func TestCompletionTargetConcurrent(t *testing.T) {
	e := newWorkMoveEnv(t)
	tk := e.ticket("Parallel", "open", e.worker)
	e.cleanTicket(tk)
	const n = 4
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = e.complete(e.workerU, "ticket", tk, `{"comment":"Gleichzeitig","minutes":10,"target":"pending","wait_until":"2099-01-02"}`)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
		default:
			t.Errorf("unerwarteter Code %d", c)
		}
	}
	if ok != 1 {
		t.Fatalf("%d erfolgreiche Anfragen, erwartet 1 (%v)", ok, codes)
	}
	if s := e.status("tickets", tk); s != "pending" {
		t.Errorf("Status %q", s)
	}
	if m := e.minutes(e.worker, "ticket", tk); m != 10 {
		t.Errorf("%d Minuten gebucht, erwartet 10", m)
	}
	if a := e.countQ(`SELECT COUNT(*)::int FROM ticket_actions WHERE ticket_id = $1::uuid`, tk); a != 1 {
		t.Errorf("%d Maßnahmen, erwartet 1", a)
	}
}

// Steht der Vorgang schon nicht mehr im gelesenen Status (anderer hat verschoben),
// wird beim Assistenten nichts gebucht.
func TestCompletionTargetChangedBooksNothing(t *testing.T) {
	e := newWorkMoveEnv(t)
	tk := e.ticket("Weg", "open", e.worker)
	e.cleanTicket(tk)
	// der andere verschiebt zuerst nach „Wartet“, dann will der Assistent auch dorthin
	e.must(func() error {
		_, err := e.pool.Exec(e.ctx, `UPDATE tickets SET status = 'pending' WHERE id = $1::uuid`, tk)
		return err
	}())
	if code := e.complete(e.workerU, "ticket", tk, `{"comment":"zu spät","minutes":10,"target":"pending","wait_until":"2099-01-02"}`); code != http.StatusConflict {
		t.Fatalf("schon dort: %d, erwartet 409", code)
	}
	if m := e.minutes(e.worker, "ticket", tk); m != 0 {
		t.Errorf("Zeit gebucht: %d", m)
	}
}
