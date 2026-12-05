//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/core/users"
)

// netAuthDo ruft einen Handler als Benutzer mit der Rolle role auf (admin = darf die Server-Einstellungen).
func netAuthDo(fn http.HandlerFunc, id string, role users.Role, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rc := chi.NewRouteContext()
	if id != "" {
		rc.URLParams.Add("id", id)
	}
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rc)
	ctx = context.WithValue(ctx, "user", &users.User{ID: pdhSystemUserID, FirstName: "Ines", LastName: "Netz", Role: role})
	w := httptest.NewRecorder()
	fn(w, req.WithContext(ctx))
	return w
}

type netAuthRow struct {
	Subnet        string
	Extra         []string
	Inside, Cards bool
}

func TestNetworkAuthFlagsIntegration(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "" }
	ctx := context.Background()
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	name := "ZZ-Auth " + sfx
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM net_segments WHERE name LIKE $1`, "ZZ-Auth "+sfx+"%")
	})
	loc := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		if w.Code != http.StatusSeeOther {
			t.Fatalf("Status %d: %s", w.Code, w.Body.String())
		}
		return w.Header().Get("Location")
	}
	read := func(n string) (id string, r netAuthRow) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT id::text, subnet, extra_subnets, counts_inside, cards_allowed FROM net_segments WHERE name = $1`, n).
			Scan(&id, &r.Subnet, &r.Extra, &r.Inside, &r.Cards); err != nil {
			t.Fatalf("Netz %q lesen: %v", n, err)
		}
		return
	}
	// 1. ohne die Server-Einstellungen: Haken setzen wird abgelehnt, nichts gespeichert
	l := loc(netAuthDo(h.NetworkSegmentSaveWeb, "", users.RoleViewer, url.Values{"name": {name}, "subnet": {"10.99.31.0/24"}, "inside": {"on"}}))
	if !strings.Contains(l, "e=auth-perm") {
		t.Fatalf("Haken ohne Recht: %s", l)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM net_segments WHERE name = $1`, name).Scan(&n)
	if n != 0 {
		t.Fatal("Netz trotz auth-perm angelegt")
	}
	// ... ohne Haken darf dieselbe Person ein Netz anlegen, auch mit mehreren Bereichen
	l = loc(netAuthDo(h.NetworkSegmentSaveWeb, "", users.RoleViewer, url.Values{"name": {name}, "subnet": {"10.99.31.0/24"}, "extra": {"10.99.32.0/24"}}))
	if !strings.Contains(l, "n=seg-new") {
		t.Fatalf("Netz ohne Haken: %s", l)
	}
	id, row := read(name)
	if row.Inside || row.Cards || len(row.Extra) != 1 {
		t.Fatalf("Stand: %+v", row)
	}
	// 2. Admin mit system.server_config: setzt den Haken
	l = loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleAdmin, url.Values{"name": {name}, "subnet": {"10.99.31.0/24"}, "extra": {"10.99.32.0/24"}, "inside": {"on"}}))
	if !strings.Contains(l, "n=seg-saved") {
		t.Fatalf("Admin: %s", l)
	}
	if _, row = read(name); !row.Inside || row.Cards {
		t.Fatalf("Haken nicht gesetzt: %+v", row)
	}
	// unzulässiger Bereich mit Haken: auth-range, Stand bleibt
	l = loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleAdmin, url.Values{"name": {name}, "subnet": {"203.0.113.0/24"}, "inside": {"on"}}))
	if !strings.Contains(l, "e=auth-range") {
		t.Errorf("öffentlicher Bereich: %s", l)
	}
	if _, row = read(name); row.Subnet != "10.99.31.0/24" {
		t.Errorf("Bereich trotz Fehler geändert: %+v", row)
	}
	// 3. ohne Recht: Bereich eines Netzes mit Haken ändern → auth-perm; weitere Bereiche ebenso
	for _, f := range []url.Values{
		{"name": {name}, "subnet": {"10.99.33.0/24"}, "extra": {"10.99.32.0/24"}},
		{"name": {name}, "subnet": {"10.99.31.0/24"}, "extra": {"10.99.34.0/24"}},
		{"name": {name}, "subnet": {"10.99.31.0/24"}},
	} {
		if l = loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleViewer, f)); !strings.Contains(l, "e=auth-perm") {
			t.Errorf("Bereich ändern ohne Recht %v: %s", f, l)
		}
	}
	// Haken zusätzlich setzen ohne Recht → auth-perm
	if l = loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleViewer, url.Values{"name": {name}, "subnet": {"10.99.31.0/24"}, "extra": {"10.99.32.0/24"}, "cards": {"on"}})); !strings.Contains(l, "e=auth-perm") {
		t.Errorf("Karten ohne Recht: %s", l)
	}
	// Name, Zweck und Notiz ändern ist erlaubt; die Haken bleiben, auch wenn das Formular sie nicht sendet
	l = loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleViewer, url.Values{"name": {name + " neu"}, "subnet": {"10.99.31.0/24"}, "extra": {"10.99.32.0/24"}, "purpose": {"Test"}, "note": {"n"}}))
	if !strings.Contains(l, "n=seg-saved") {
		t.Fatalf("Name ändern: %s", l)
	}
	name += " neu"
	if _, row = read(name); !row.Inside || row.Subnet != "10.99.31.0/24" || len(row.Extra) != 1 {
		t.Errorf("Haken oder Bereiche verloren: %+v", row)
	}
	// Admin ändert die Haken: was im Formular fehlt, gilt als entfernt
	l = loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleAdmin, url.Values{"name": {name}, "subnet": {"10.99.31.0/24"}, "extra": {"10.99.32.0/24"}, "cards": {"on"}}))
	if !strings.Contains(l, "n=seg-saved") {
		t.Fatalf("Admin ändert Haken: %s", l)
	}
	if _, row = read(name); row.Inside || !row.Cards {
		t.Errorf("Haken nach Änderung: %+v", row)
	}
	// 4. Löschen eines Netzes mit Haken: system.network_admin allein reicht nicht
	if l = loc(netAuthDo(h.NetworkSegmentDeleteWeb, id, users.RoleViewer, url.Values{})); !strings.Contains(l, "e=auth-perm") {
		t.Errorf("Löschen ohne Recht: %s", l)
	}
	if _, row = read(name); !row.Cards {
		t.Fatal("Netz trotz Ablehnung gelöscht")
	}
	// Löschen eines Netzes ohne Haken genügt weiter mit system.network_admin
	plain := "ZZ-Auth " + sfx + " plain"
	loc(netAuthDo(h.NetworkSegmentSaveWeb, "", users.RoleViewer, url.Values{"name": {plain}}))
	pid, _ := read(plain)
	if l = loc(netAuthDo(h.NetworkSegmentDeleteWeb, pid, users.RoleViewer, url.Values{})); !strings.Contains(l, "n=seg-deleted") {
		t.Errorf("Löschen ohne Haken: %s", l)
	}
	// 5. Der Zwischenspeicher wird nach dem Speichern und Löschen verworfen
	inCards := func() bool {
		for _, p := range h.authNets(ctx).Cards {
			if p.Name == name {
				return true
			}
		}
		return false
	}
	if !inCards() {
		t.Error("Netz mit Haken „Karten“ nicht in der Einstellung")
	}
	if l = loc(netAuthDo(h.NetworkSegmentDeleteWeb, id, users.RoleAdmin, url.Values{})); !strings.Contains(l, "n=seg-deleted") {
		t.Errorf("Admin löscht: %s", l)
	}
	if inCards() {
		t.Error("Zwischenspeicher nach dem Löschen nicht verworfen")
	}
}

// Übernimmt der Controller einen anderen Adressbereich für ein Netz mit Haken, fallen die Haken weg
// und die Administratoren bekommen eine Nachricht. Bleibt der Bereich gleich, bleibt alles.
func TestNetworkAdoptClearsFlagsIntegration(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	ctx := context.Background()
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	name := "ZZ-Adopt " + sfx
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO net_segments (name, subnet, extra_subnets, counts_inside, cards_allowed, source, ext_id)
		VALUES ($1, '10.99.41.0/24', ARRAY['10.99.42.0/24'], true, true, 'unifi', $2) RETURNING id::text`, name, "zz-"+sfx).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM chat_messages WHERE body LIKE $1`, "%"+name+"%")
		_, _ = pool.Exec(c, `DELETE FROM net_segments WHERE name = $1`, name)
	})
	// ein Administrator, damit die Nachricht ankommt (die Testdatenbank hat womöglich keinen)
	var adminID string
	if err := pool.QueryRow(ctx, `INSERT INTO users (username, email, password_hash, first_name, last_name, role, department, phone)
		VALUES ($1::text, $1::text || '@x', 'x', 'T', 'U', 'admin', '', '') RETURNING id::text`, "zz-adopt-"+sfx).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM chat_messages WHERE conversation_id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, adminID)
		_, _ = pool.Exec(c, `DELETE FROM chat_conversations WHERE id IN (SELECT conversation_id FROM chat_members WHERE user_id = $1::uuid)`, adminID)
		_, _ = pool.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, adminID)
	})
	row := func(subnet string) netSuggRow {
		return netSuggRow{Kind: netKindSegment, State: netStateDiff, Source: "unifi", PDHID: id, ExtID: "zz-" + sfx,
			net: &netCtlNet{Name: name, Subnet: subnet, ExtID: "zz-" + sfx}}
	}
	msgs := func() int {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE body LIKE $1`, "%Netz „"+name+"“: Adressbereich aus UniFi übernommen%").Scan(&n)
		return n
	}
	// gleicher Bereich: nichts ändert sich
	if err := h.netAdopt(ctx, []netSuggRow{row("10.99.41.0/24")}); err != nil {
		t.Fatal(err)
	}
	var in, ca bool
	_ = pool.QueryRow(ctx, `SELECT counts_inside, cards_allowed FROM net_segments WHERE id = $1::uuid`, id).Scan(&in, &ca)
	if !in || !ca || msgs() != 0 {
		t.Fatalf("gleicher Bereich: inside=%v cards=%v Nachrichten=%d", in, ca, msgs())
	}
	// anderer Bereich: Haken weg, Nachricht an jeden Administrator
	h.forgetAuthNets()
	if err := h.netAdopt(ctx, []netSuggRow{row("10.99.43.0/24")}); err != nil {
		t.Fatal(err)
	}
	var sub string
	_ = pool.QueryRow(ctx, `SELECT subnet, counts_inside, cards_allowed FROM net_segments WHERE id = $1::uuid`, id).Scan(&sub, &in, &ca)
	if sub != "10.99.43.0/24" || in || ca {
		t.Fatalf("anderer Bereich: %q inside=%v cards=%v", sub, in, ca)
	}
	admins := len(h.adminIDs(ctx))
	if got := msgs(); admins == 0 || got != admins {
		t.Errorf("Nachrichten: %d, erwartet %d (je Administrator eine)", got, admins)
	}
	for _, p := range h.authNets(ctx).Inside {
		if p.Name == name {
			t.Error("Zwischenspeicher nach dem Übernehmen nicht verworfen")
		}
	}
	// ein Netz ohne Haken bekommt keine Nachricht
	before := msgs()
	if err := h.netAdopt(ctx, []netSuggRow{row("10.99.44.0/24")}); err != nil {
		t.Fatal(err)
	}
	if msgs() != before {
		t.Error("Nachricht für ein Netz ohne Haken")
	}
}

// Ein NULL-Element in extra_subnets macht nicht die ganze Einstellung „gestört“.
func TestAuthNetsNullElementIntegration(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	ctx := context.Background()
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	name := "ZZ-Null " + sfx
	if _, err := pool.Exec(ctx, `INSERT INTO net_segments (name, subnet, extra_subnets, counts_inside) VALUES ($1, '10.99.51.0/24', ARRAY['10.99.52.0/24', NULL]::text[], true)`, name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM net_segments WHERE name = $1`, name) })
	h.forgetAuthNets()
	cfg := h.authNets(ctx)
	if cfg.Broken {
		t.Fatal("NULL-Element: Einstellung als gestört gelesen")
	}
	n := 0
	for _, p := range cfg.Inside {
		if p.Name == name {
			n++
		}
	}
	if n != 2 {
		t.Errorf("Bereiche des Netzes: %d, erwartet 2", n)
	}
}
