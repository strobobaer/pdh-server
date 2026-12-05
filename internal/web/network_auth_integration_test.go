//go:build integration

package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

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
	keepCardNetsExplicit(t, h, pool)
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
	// war es das letzte Kartennetz, kommt der Hinweis „cards-private“ statt „seg-deleted“
	if l = loc(netAuthDo(h.NetworkSegmentDeleteWeb, id, users.RoleAdmin, url.Values{})); !strings.Contains(l, "n=seg-deleted") && !strings.Contains(l, "n=cards-private") {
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
	keepCardNetsExplicit(t, h, pool)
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
	msgsLike := func(suffix string) int {
		var n int
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM chat_messages WHERE body LIKE $1`, "%Netz „"+name+"“: Adressbereich aus UniFi übernommen%"+suffix+"%").Scan(&n)
		return n
	}
	msgs := func() int { return msgsLike("") }
	state := func() (sub string, in, ca bool) {
		_ = pool.QueryRow(ctx, `SELECT subnet, counts_inside, cards_allowed FROM net_segments WHERE id = $1::uuid`, id).Scan(&sub, &in, &ca)
		return
	}
	reset := func(sub string, in, ca bool) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE net_segments SET subnet = $2, counts_inside = $3, cards_allowed = $4 WHERE id = $1::uuid`, id, sub, in, ca); err != nil {
			t.Fatal(err)
		}
		_, _ = pool.Exec(ctx, `DELETE FROM chat_messages WHERE body LIKE $1`, "%"+name+"%")
		h.forgetAuthNets()
	}
	inCache := func() bool {
		for _, p := range h.authNets(ctx).Inside {
			if p.Name == name {
				return true
			}
		}
		return false
	}
	var others int // andere Netze mit Haken in der Testdatenbank (außer diesem)
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM net_segments WHERE (counts_inside OR cards_allowed) AND id <> $1::uuid`, id).Scan(&others)
	const noneMsg = "Kein Netz ist mehr als innerhalb markiert"

	// gleicher Bereich: nichts ändert sich, auch ohne Server-Einstellungen
	if err := h.netAdopt(ctx, []netSuggRow{row("10.99.41.0/24")}, false); err != nil {
		t.Fatal(err)
	}
	if sub, in, ca := state(); sub != "10.99.41.0/24" || !in || !ca || msgs() != 0 {
		t.Fatalf("gleicher Bereich: %q inside=%v cards=%v Nachrichten=%d", sub, in, ca, msgs())
	}
	// (a) anderer Bereich, Netz mit Haken, ohne Server-Einstellungen: abgelehnt, nichts ändert sich
	err := h.netAdopt(ctx, []netSuggRow{row("10.99.43.0/24")}, false)
	if netAdoptKey(err, "") != "auth-perm" {
		t.Fatalf("ohne Recht: Fehler %v, erwartet auth-perm", err)
	}
	if sub, in, ca := state(); sub != "10.99.41.0/24" || !in || !ca || msgs() != 0 {
		t.Fatalf("abgelehnt, aber geändert: %q inside=%v cards=%v Nachrichten=%d", sub, in, ca, msgs())
	}
	// (c1) mit Server-Einstellungen: Haken weg, Nachricht an jeden Administrator
	if !inCache() {
		t.Fatal("Netz mit Haken nicht im Zwischenspeicher")
	}
	if err := h.netAdopt(ctx, []netSuggRow{row("10.99.43.0/24")}, true); err != nil {
		t.Fatal(err)
	}
	if sub, in, ca := state(); sub != "10.99.43.0/24" || in || ca {
		t.Fatalf("anderer Bereich: %q inside=%v cards=%v", sub, in, ca)
	}
	admins := len(h.adminIDs(ctx))
	if got := msgs(); admins == 0 || got != admins {
		t.Errorf("Nachrichten: %d, erwartet %d (je Administrator eine)", got, admins)
	}
	if inCache() {
		t.Error("Zwischenspeicher nach dem Übernehmen nicht verworfen")
	}
	if others == 0 && msgsLike(noneMsg) != admins {
		t.Error("Netz war das einzige mit Haken: Zusatz „Kein Netz ist mehr …“ fehlt")
	}
	if others > 0 {
		t.Logf("%d andere Netze mit Haken in der Testdatenbank – Zusatz nur mit zweitem Netz geprüft", others)
	}
	// (c2) ein zweites Netz hat die Haken noch: kein Zusatz
	var otherID string
	if err := pool.QueryRow(ctx, `INSERT INTO net_segments (name, subnet, counts_inside, cards_allowed) VALUES ($1, '10.99.45.0/24', true, true) RETURNING id::text`, name+" zwei").Scan(&otherID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM net_segments WHERE id = $1::uuid`, otherID)
	})
	reset("10.99.41.0/24", true, true)
	if err := h.netAdopt(ctx, []netSuggRow{row("10.99.46.0/24")}, true); err != nil {
		t.Fatal(err)
	}
	if got := msgs(); admins == 0 || got != admins {
		t.Errorf("zweites Netz: Nachrichten %d, erwartet %d", got, admins)
	}
	if msgsLike(noneMsg) != 0 {
		t.Error("Zusatz „Kein Netz ist mehr …“ trotz zweitem Netz mit Haken")
	}
	// (b) Netz ohne Haken: auch ohne Server-Einstellungen übernommen, keine Nachricht
	reset("10.99.41.0/24", false, false)
	if err := h.netAdopt(ctx, []netSuggRow{row("10.99.44.0/24")}, false); err != nil {
		t.Fatal(err)
	}
	if sub, _, _ := state(); sub != "10.99.44.0/24" || msgs() != 0 {
		t.Errorf("Netz ohne Haken: %q Nachrichten=%d", sub, msgs())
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

// keepCardNetsExplicit stellt den Stand „Kartennetze ausdrücklich gewählt“ nach dem Test wieder her.
func keepCardNetsExplicit(t *testing.T, h *Handler, pool interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}) {
	t.Helper()
	var old *string
	_ = pool.QueryRow(context.Background(), `SELECT value FROM app_settings WHERE key = $1`, keyAuthCardNetsExplicit).Scan(&old)
	t.Cleanup(func() {
		c := context.Background()
		if old == nil {
			_, _ = pool.Exec(c, `DELETE FROM app_settings WHERE key = $1`, keyAuthCardNetsExplicit)
		} else {
			_, _ = pool.Exec(c, `UPDATE app_settings SET value = $2 WHERE key = $1`, keyAuthCardNetsExplicit, *old)
		}
		h.forgetAuthNets()
	})
}

// G5: Bestand ohne gespeicherten Stand – ein Netz mit Haken gilt als ausdrücklich gewählt. Änderungen an
// den Kartennetzen warten auf die Sperre cardNetsLockName.
func TestCardNetsLegacyAndLockIntegration(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "" }
	ctx := context.Background()
	keepCardNetsExplicit(t, h, pool)
	var others int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM net_segments WHERE cards_allowed`).Scan(&others)
	if others > 0 {
		t.Skipf("%d Netze mit Haken „Karten erlaubt“ in der Testdatenbank", others)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, keyAuthCardNetsExplicit); err != nil {
		t.Fatal(err)
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	name := "ZZ-Bestand " + sfx
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM net_segments WHERE name = $1`, name) })
	// wie vor dem Update: Netz mit Haken, aber kein Stand
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO net_segments (name, subnet, cards_allowed) VALUES ($1, '10.99.71.0/24', true) RETURNING id::text`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	h.forgetAuthNets()
	if cfg := h.authNets(ctx); !cfg.CardsExplicit || cfg.NoCardNets() {
		t.Fatalf("Bestand mit Kartennetz: %+v", cfg)
	}
	// eine laufende Änderung hält das Speichern auf, bis sie fertig ist
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, cardNetsLockName); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		w := netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleAdmin, url.Values{"name": {name}, "subnet": {"10.99.71.0/24"}})
		done <- w.Header().Get("Location")
	}()
	select {
	case l := <-done:
		t.Fatalf("Speichern lief trotz Sperre durch: %s", l)
	case <-time.After(400 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case l := <-done:
		if !strings.Contains(l, "n=cards-private") {
			t.Errorf("nach der Sperre: %s", l)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Speichern hängt")
	}
}

// Kartennetze ausdrücklich gewählt (F7): Der erste Haken setzt den Stand; fällt der letzte Haken durch
// eine Übernahme aus dem Controller weg, gehen Karten nur noch an gekoppelten Terminals. Wählt ein
// Administrator den letzten Haken selbst ab oder löscht das Netz, gilt wieder „jede private Adresse“ –
// mit Hinweis.
func TestCardNetsExplicitIntegration(t *testing.T) {
	h, pool, _ := itNetPageEnv(t)
	h.hasPermHook = func(_ *http.Request, p string) bool { return p != "" }
	ctx := context.Background()
	keepCardNetsExplicit(t, h, pool)
	var others int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM net_segments WHERE cards_allowed`).Scan(&others)
	if others > 0 {
		t.Skipf("%d Netze mit Haken „Karten erlaubt“ in der Testdatenbank – der letzte Haken lässt sich nicht prüfen", others)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM app_settings WHERE key = $1`, keyAuthCardNetsExplicit); err != nil {
		t.Fatal(err)
	}
	sfx := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	name := "ZZ-Karten " + sfx
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, `DELETE FROM chat_messages WHERE body LIKE $1`, "%"+name+"%")
		_, _ = pool.Exec(c, `DELETE FROM net_segments WHERE name = $1`, name)
	})
	explicit := func() string {
		var v *string
		_ = pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keyAuthCardNetsExplicit).Scan(&v)
		if v == nil {
			return ""
		}
		return *v
	}
	loc := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		if w.Code != http.StatusSeeOther {
			t.Fatalf("Status %d: %s", w.Code, w.Body.String())
		}
		return w.Header().Get("Location")
	}
	privateCard := func() bool {
		h.forgetAuthNets()
		return classifyOrigin(netip.MustParseAddr("10.98.7.5"), viaDirect, h.authNets(ctx)).CardNet
	}
	if !privateCard() {
		t.Fatal("ohne Haken muss eine private Adresse Kartennetz sein")
	}
	// 1. erster Haken: ausdrücklich gewählt
	form := url.Values{"name": {name}, "subnet": {"10.99.61.0/24"}, "cards": {"on"}}
	if l := loc(netAuthDo(h.NetworkSegmentSaveWeb, "", users.RoleAdmin, form)); !strings.Contains(l, "n=seg-new") {
		t.Fatalf("anlegen: %s", l)
	}
	if explicit() != "1" {
		t.Fatalf("nach dem ersten Haken: %q", explicit())
	}
	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM net_segments WHERE name = $1`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// 2. Übernahme aus UniFi mit anderem Bereich: Haken weg, Stand bleibt – keine private Adresse ist Kartennetz
	if _, err := pool.Exec(ctx, `UPDATE net_segments SET source = 'unifi', ext_id = $2 WHERE id = $1::uuid`, id, "zz-k-"+sfx); err != nil {
		t.Fatal(err)
	}
	row := netSuggRow{Kind: netKindSegment, State: netStateDiff, Source: "unifi", PDHID: id, ExtID: "zz-k-" + sfx,
		net: &netCtlNet{Name: name, Subnet: "10.99.62.0/24", ExtID: "zz-k-" + sfx}}
	if err := h.netAdopt(ctx, []netSuggRow{row}, true); err != nil {
		t.Fatal(err)
	}
	h.forgetAuthNets()
	if cfg := h.authNets(ctx); explicit() != "1" || !cfg.NoCardNets() {
		t.Fatalf("nach der Übernahme: Stand %q, %+v", explicit(), cfg)
	}
	if privateCard() {
		t.Error("nach der Übernahme darf keine private Adresse Kartennetz sein")
	}
	// 3. Administrator setzt den Haken wieder und wählt ihn selbst ab: Hinweis, wieder privat
	form = url.Values{"name": {name}, "subnet": {"10.99.62.0/24"}, "cards": {"on"}}
	loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleAdmin, form))
	form = url.Values{"name": {name}, "subnet": {"10.99.62.0/24"}}
	if l := loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleAdmin, form)); !strings.Contains(l, "n=cards-private") {
		t.Errorf("abwählen: %s", l)
	}
	if explicit() != "0" || !privateCard() {
		t.Errorf("nach dem Abwählen: Stand %q", explicit())
	}
	// 4. Haken setzen und das Netz löschen: ebenso
	form = url.Values{"name": {name}, "subnet": {"10.99.62.0/24"}, "cards": {"on"}}
	loc(netAuthDo(h.NetworkSegmentSaveWeb, id, users.RoleAdmin, form))
	if explicit() != "1" {
		t.Fatalf("Haken wieder gesetzt: %q", explicit())
	}
	if l := loc(netAuthDo(h.NetworkSegmentDeleteWeb, id, users.RoleAdmin, url.Values{})); !strings.Contains(l, "n=cards-private") {
		t.Errorf("löschen: %s", l)
	}
	if explicit() != "0" || !privateCard() {
		t.Errorf("nach dem Löschen: Stand %q", explicit())
	}
}
