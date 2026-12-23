//go:build integration

package web

// E-Mail-Eingang gegen eine echte Datenbank, mit einer Attrappe für Microsoft Graph und einem Attrappen-Virenscanner.
// Aufruf: PDH_TEST_DSN=postgres://... go test -tags integration -run Mailin ./internal/web/

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"pdh/internal/modules/attachments"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
	"pdh/pkg/config"
)

const mailinPass = "mx.protection.outlook.com; spf=pass smtp.mailfrom=firma.de; dkim=pass header.d=firma.de; dmarc=pass action=none header.from=firma.de; compauth=pass reason=100"
const mailinFail = "mx.protection.outlook.com; spf=fail; dkim=none; dmarc=fail action=oreject header.from=firma.de; compauth=fail reason=000"

type fakeAtt struct {
	ID, Name, Type string
	Data           []byte
}

type fakeGraph struct {
	mu    sync.Mutex
	inbox []map[string]any
	atts  map[string][]fakeAtt
	moved map[string]bool
	sent  []map[string]any
}

func (g *fakeGraph) add(id, internetID, from, subject, body string, headers [][2]string, atts ...fakeAtt) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var hs []map[string]string
	for _, h := range headers {
		hs = append(hs, map[string]string{"name": h[0], "value": h[1]})
	}
	g.inbox = append(g.inbox, map[string]any{
		"id": id, "internetMessageId": internetID, "subject": subject,
		"receivedDateTime": time.Now().UTC().Format(time.RFC3339),
		"from":             map[string]any{"emailAddress": map[string]string{"name": "Absender", "address": from}},
		"body":             map[string]string{"contentType": "text", "content": body},
		"hasAttachments":   len(atts) > 0, "internetMessageHeaders": hs,
	})
	if g.atts == nil {
		g.atts = map[string][]fakeAtt{}
	}
	g.atts[id] = atts
}

func (g *fakeGraph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/oauth2/v2.0/token"):
		_, _ = w.Write([]byte(`{"access_token":"tok"}`))
	case r.Header.Get("Authorization") != "Bearer tok":
		w.WriteHeader(http.StatusUnauthorized)
	case strings.HasSuffix(p, "/mailFolders/inbox/messages"):
		var out []map[string]any
		for _, m := range g.inbox {
			if !g.moved[m["id"].(string)] {
				out = append(out, m)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": out})
	case strings.HasSuffix(p, "/mailFolders") && r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{"value":[{"id":"F1","displayName":"PDH verarbeitet"}]}`))
	case strings.HasSuffix(p, "/move") && r.Method == http.MethodPost:
		id := strings.Split(strings.TrimPrefix(p[strings.Index(p, "/messages/"):], "/messages/"), "/")[0]
		if g.moved == nil {
			g.moved = map[string]bool{}
		}
		g.moved[id] = true
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{}`))
	case strings.HasSuffix(p, "/sendMail"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.sent = append(g.sent, body)
		w.WriteHeader(http.StatusAccepted)
	case strings.HasSuffix(p, "/$value"):
		parts := strings.Split(p, "/")
		aid, mid := parts[len(parts)-2], parts[len(parts)-4]
		for _, a := range g.atts[mid] {
			if a.ID == aid {
				_, _ = w.Write(a.Data)
				return
			}
		}
		http.NotFound(w, r)
	case strings.HasSuffix(p, "/attachments"):
		parts := strings.Split(p, "/")
		var list []map[string]any
		for _, a := range g.atts[parts[len(parts)-2]] {
			list = append(list, map[string]any{"id": a.ID, "@odata.type": "#microsoft.graph.fileAttachment", "name": a.Name,
				"contentType": a.Type, "size": len(a.Data), "isInline": false})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"value": list})
	default:
		http.NotFound(w, r)
	}
}

// fakeClamd: Attrappe eines Virenscanners; Daten mit „EICAR“ gelten als verseucht.
func fakeClamd(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				cmd := make([]byte, len("zINSTREAM\x00"))
				if _, err := io.ReadFull(c, cmd); err != nil {
					return
				}
				var all []byte
				for {
					var hdr [4]byte
					if _, err := io.ReadFull(c, hdr[:]); err != nil {
						return
					}
					n := binary.BigEndian.Uint32(hdr[:])
					if n == 0 {
						break
					}
					buf := make([]byte, n)
					if _, err := io.ReadFull(c, buf); err != nil {
						return
					}
					all = append(all, buf...)
				}
				if strings.Contains(string(all), "EICAR") {
					_, _ = c.Write([]byte("stream: Eicar-Test-Signature FOUND\x00"))
				} else {
					_, _ = c.Write([]byte("stream: OK\x00"))
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

type mailinEnv struct {
	*srEnv
	g       *fakeGraph
	mbID    string
	mb      mailinMailbox
	known   string
	knownAd string
	box     string
}

func newMailinEnv(t *testing.T, withClamd bool) *mailinEnv {
	t.Helper()
	e := &mailinEnv{srEnv: newSREnv(t), g: &fakeGraph{}}
	e.inRepoRoot() // uploads/ liegt im Hauptordner
	srv := httptest.NewServer(e.g)
	t.Cleanup(srv.Close)
	oldLogin, oldGraph := microsoftLoginBase, microsoftGraphBase
	microsoftLoginBase, microsoftGraphBase = srv.URL, srv.URL
	t.Cleanup(func() { microsoftLoginBase, microsoftGraphBase = oldLogin, oldGraph })
	e.h.tickets = tickets.NewService(tickets.NewRepository(e.pool))
	e.h.faults = faults.NewService(faults.NewRepository(e.pool), nil)
	e.h.ConfigureMail(config.MailConfig{Transport: "graph", From: "pdh-system" + e.sfx + "@firma.de"})
	e.h.ConfigureMicrosoft(MicrosoftOAuthConfig{TenantID: "tenant-1", ClientID: "app", ClientSecret: "geheim"})

	e.box = "eingang" + e.sfx + "@firma.de"
	clam := ""
	if withClamd {
		clam = fakeClamd(t)
	}
	e.mbID = e.id(`INSERT INTO mailin_mailboxes (name, address, enabled, clamd_addr, per_sender_hour) VALUES ('Test ' || $1::text, $2, true, $3, 1000) RETURNING id::text`, e.sfx, e.box, clam)
	var err error
	e.mb, err = e.h.mailinMailboxByID(e.ctx, e.mbID)
	e.must(err)
	e.known = e.user("mailknown", e.role, false)
	e.knownAd = "known" + e.sfx + "@firma.de"
	e.exec(`UPDATE users SET email = $2 WHERE id = $1::uuid`, e.known, e.knownAd)
	t.Cleanup(func() {
		bg := context.Background()
		rows, _ := e.pool.Query(bg, `SELECT ref_type, ref_id::text FROM mailin_messages WHERE mailbox_id = $1::uuid AND ref_id IS NOT NULL`, e.mbID)
		type ref struct{ typ, id string }
		var refs []ref
		for rows != nil && rows.Next() {
			var r ref
			if rows.Scan(&r.typ, &r.id) == nil {
				refs = append(refs, r)
			}
		}
		if rows != nil {
			rows.Close()
		}
		mrows, _ := e.pool.Query(bg, `SELECT id::text FROM mailin_messages WHERE mailbox_id = $1::uuid`, e.mbID)
		var msgs []string
		for mrows != nil && mrows.Next() {
			var id string
			if mrows.Scan(&id) == nil {
				msgs = append(msgs, id)
			}
		}
		if mrows != nil {
			mrows.Close()
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM mailin_mailboxes WHERE id = $1::uuid`, e.mbID)
		for _, id := range msgs {
			_ = os.RemoveAll(filepath.Join(attachments.UploadDir, mailinDir, id))
		}
		for _, r := range refs {
			_, _ = e.pool.Exec(bg, `DELETE FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid`, r.typ, r.id)
			_, _ = e.pool.Exec(bg, `DELETE FROM record_history WHERE ref_type = $1 AND ref_id = $2::uuid`, r.typ, r.id)
			_, _ = e.pool.Exec(bg, `DELETE FROM `+map[string]string{"ticket": "tickets", "fault": "faults"}[r.typ]+` WHERE id = $1::uuid`, r.id)
			_ = os.RemoveAll(filepath.Join(attachments.UploadDir, r.typ, r.id))
		}
		_, _ = e.pool.Exec(bg, `DELETE FROM mailin_blocked WHERE address LIKE '%' || $1::text || '%'`, e.sfx)
	})
	return e
}

func (e *mailinEnv) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	e.must(e.pool.QueryRow(e.ctx, q, args...).Scan(&n))
	return n
}

func (e *mailinEnv) poll() {
	e.t.Helper()
	_, err := e.h.mailinPoll(e.ctx, e.mb)
	e.must(err)
}

func (e *mailinEnv) status(internetID string) (status, reason string) {
	e.t.Helper()
	e.must(e.pool.QueryRow(e.ctx, `SELECT status, reason FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = $2`, e.mbID, internetID).Scan(&status, &reason))
	return
}

func TestMailinIngestIntegration(t *testing.T) {
	e := newMailinEnv(t, true)
	g := e.g
	pdf := fakeAtt{ID: "a1", Name: "bericht.pdf", Type: "application/pdf", Data: []byte("%PDF-1.4 harmlos")}
	exe := fakeAtt{ID: "a2", Name: "tool.exe", Type: "application/octet-stream", Data: []byte("MZ")}
	virus := fakeAtt{ID: "a3", Name: "rechnung.pdf", Type: "application/pdf", Data: []byte("%PDF EICAR")}
	pass := [][2]string{{"Authentication-Results", mailinPass}}

	g.add("g1", "<m1@x>", e.knownAd, "Tür klemmt", "Die Tür an Halle 2 klemmt.", pass, pdf, exe)
	g.add("g2", "<m2@x>", e.knownAd, "Störung Presse 3", "Presse steht.", pass)
	g.add("g3", "<m3@x>", e.knownAd, "Gefälscht", "x", [][2]string{{"Authentication-Results", mailinFail}})
	g.add("g4", "<m4@x>", e.knownAd, "Gefälscht unten", "x", [][2]string{{"Authentication-Results", mailinFail}, {"Authentication-Results", mailinPass}})
	g.add("g5", "<m5@x>", "fremd"+e.sfx+"@firma.de", "Hallo vom Fremden", "bitte helfen", pass)
	g.add("g6", "<m6@x>", e.knownAd, "Abwesend", "bin weg", append([][2]string{{"Auto-Submitted", "auto-replied"}}, pass...))
	g.add("g7", "<m7@x>", e.knownAd, "Mit Virus", "Rechnung anbei", pass, virus)
	g.add("g8", "<m8@x>", e.box, "Von mir selbst", "Schleife", pass)
	g.add("g9", "<m9@x>", e.knownAd, "AW: [PDH-T-ABCD2345] Tür", "Ergänzung", pass)

	e.poll()

	// bekannter Absender, bestanden: Ticket mit geprüftem PDF; ausführbare Datei bleibt draußen
	if st, _ := e.status("<m1@x>"); st != "created" {
		t.Fatalf("m1: %s", st)
	}
	var tid, code string
	e.must(e.pool.QueryRow(e.ctx, `SELECT ref_id::text, ref_code FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = '<m1@x>'`, e.mbID).Scan(&tid, &code))
	var origin, reporter string
	e.must(e.pool.QueryRow(e.ctx, `SELECT origin, created_by::text FROM tickets WHERE id = $1::uuid`, tid).Scan(&origin, &reporter))
	if origin != "mail" || reporter != e.known {
		t.Fatalf("Herkunft/Ersteller: %q %q", origin, reporter)
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND filename = 'bericht.pdf'`, tid); n != 1 {
		t.Fatalf("PDF am Ticket: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'ticket' AND ref_id = $1::uuid`, tid); n != 1 {
		t.Fatalf("zu viele Anhänge am Ticket: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM mailin_attachments a JOIN mailin_messages m ON m.id = a.message_id WHERE m.internet_id = '<m1@x>' AND m.mailbox_id = $1::uuid AND a.filename = 'tool.exe' AND a.status = 'blocked_type' AND a.filepath = ''`, e.mbID); n != 1 {
		t.Fatal("ausführbare Datei nicht als gesperrte Art vermerkt oder gespeichert")
	}
	// „Störung“ im Betreff
	if st, _ := e.status("<m2@x>"); st != "created" {
		t.Fatalf("m2: %s", st)
	}
	if n := e.count(`SELECT count(*) FROM faults f JOIN mailin_messages m ON m.ref_id = f.id WHERE m.internet_id = '<m2@x>' AND m.mailbox_id = $1::uuid AND f.origin = 'mail'`, e.mbID); n != 1 {
		t.Fatal("Störung nicht angelegt")
	}
	// gefälschter Absender (Prüfung nicht bestanden, auch wenn eine untere Zeile „pass“ sagt): nur Prüfliste, nie ein Vorgang
	for _, id := range []string{"<m3@x>", "<m4@x>"} {
		if st, why := e.status(id); st != "review" || why != "auth" {
			t.Fatalf("%s: %s/%s", id, st, why)
		}
	}
	if st, why := e.status("<m5@x>"); st != "review" || why != "unknown" {
		t.Fatalf("Fremder: %s/%s", st, why)
	}
	if st, why := e.status("<m6@x>"); st != "discarded" || why != "auto" {
		t.Fatalf("Autoantwort: %s/%s", st, why)
	}
	if st, why := e.status("<m8@x>"); st != "discarded" || why != "own" {
		t.Fatalf("eigene Adresse: %s/%s", st, why)
	}
	if st, why := e.status("<m9@x>"); st != "review" || why != "reply_unknown" { // Bezugscode gehört zu keinem Vorgang
		t.Fatalf("Antwort: %s/%s", st, why)
	}
	// verseuchter Anhang: Prüfliste, Datei nicht angelegt, nichts am Vorgang
	if st, why := e.status("<m7@x>"); st != "review" || why != "virus" {
		t.Fatalf("Virus: %s/%s", st, why)
	}
	if n := e.count(`SELECT count(*) FROM mailin_attachments a JOIN mailin_messages m ON m.id = a.message_id WHERE m.mailbox_id = $1::uuid AND a.status = 'infected' AND a.filepath = ''`, e.mbID); n != 1 {
		t.Fatal("verseuchter Anhang nicht gesperrt")
	}
	// verworfene Mails behalten keinen Text
	if n := e.count(`SELECT count(*) FROM mailin_messages WHERE mailbox_id = $1::uuid AND status = 'discarded' AND (body <> '' OR subject <> '')`, e.mbID); n != 0 {
		t.Fatal("verworfene Mail mit Text")
	}
	// alle Mails sind aus dem Posteingang verschoben
	for _, id := range []string{"g1", "g2", "g3", "g4", "g5", "g6", "g7", "g8", "g9"} {
		if !g.moved[id] {
			t.Fatalf("%s nicht verschoben", id)
		}
	}
	// Eingangsbestätigung: genau eine (an den bekannten Absender nach dem Anlegen), mit Bezugscode im Betreff
	if len(g.sent) != 2 { // m1 (Ticket) und m2 (Störung)
		t.Fatalf("Bestätigungen: %d", len(g.sent))
	}
	msg := g.sent[0]["message"].(map[string]any)
	if !strings.Contains(msg["subject"].(string), "[PDH-T-"+code[len(code)-8:]+"]") && !strings.Contains(msg["subject"].(string), code) {
		t.Fatalf("Betreff ohne Bezugscode: %v (Code %s)", msg["subject"], code)
	}
	hs, _ := msg["internetMessageHeaders"].([]any)
	if len(hs) == 0 || hs[0].(map[string]any)["name"] != "X-PDH-Auto" {
		t.Fatal("Bestätigung ohne X-PDH-Auto")
	}

	// Doppelte: dieselbe Nachrichten-ID noch einmal im Posteingang – kein zweiter Vorgang
	g.add("g1b", "<m1@x>", e.knownAd, "Tür klemmt", "Die Tür an Halle 2 klemmt.", pass)
	before := e.count(`SELECT count(*) FROM tickets WHERE origin = 'mail' AND created_by = $1::uuid`, e.known)
	e.poll()
	if after := e.count(`SELECT count(*) FROM tickets WHERE origin = 'mail' AND created_by = $1::uuid`, e.known); after != before {
		t.Fatalf("Doppelte legen einen zweiten Vorgang an: %d -> %d", before, after)
	}
	if !g.moved["g1b"] {
		t.Fatal("Doppelte wird nicht verschoben")
	}
	if len(g.sent) != 2 {
		t.Fatal("Bestätigung für Doppelte")
	}
}

func TestMailinAttachmentRulesIntegration(t *testing.T) {
	// Ohne Virenscanner bleiben alle Anhänge gesperrt (kein Anhang am Vorgang), zu große und ausführbare ohnehin.
	e := newMailinEnv(t, false)
	e.exec(`UPDATE mailin_mailboxes SET max_attachment_mb = 1 WHERE id = $1::uuid`, e.mbID)
	var err error
	e.mb, err = e.h.mailinMailboxByID(e.ctx, e.mbID)
	e.must(err)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	big := make([]byte, 2<<20)
	e.g.add("h1", "<a1@x>", e.knownAd, "Mit Anhängen", "text", pass,
		fakeAtt{ID: "b1", Name: "ok.pdf", Type: "application/pdf", Data: []byte("%PDF-1.4")},
		fakeAtt{ID: "b2", Name: "gross.pdf", Type: "application/pdf", Data: big},
		fakeAtt{ID: "b3", Name: "doppelt.pdf.exe", Type: "application/pdf", Data: []byte("MZ")})
	e.poll()
	if st, _ := e.status("<a1@x>"); st != "created" {
		t.Fatalf("Status %s", st)
	}
	var tid string
	e.must(e.pool.QueryRow(e.ctx, `SELECT ref_id::text FROM mailin_messages WHERE mailbox_id = $1::uuid`, e.mbID).Scan(&tid))
	if n := e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'ticket' AND ref_id = $1::uuid`, tid); n != 0 {
		t.Fatalf("Anhänge am Vorgang trotz fehlendem Scanner: %d", n)
	}
	for name, want := range map[string]string{"ok.pdf": "unscanned", "gross.pdf": "too_large", "doppelt.pdf.exe": "blocked_type"} {
		if n := e.count(`SELECT count(*) FROM mailin_attachments WHERE filename = $1 AND status = $2 AND message_id IN (SELECT id FROM mailin_messages WHERE mailbox_id = $3::uuid)`, name, want, e.mbID); n != 1 {
			t.Fatalf("%s: Status %s fehlt", name, want)
		}
	}
	// gesperrte Anhänge gibt die Prüfliste nicht heraus
	reviewer := e.person("mailrev", permMailinReview)
	e.warm()
	var attID, msgID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT a.id::text, a.message_id::text FROM mailin_attachments a JOIN mailin_messages m ON m.id = a.message_id WHERE m.mailbox_id = $1::uuid AND a.filename = 'ok.pdf'`, e.mbID).Scan(&attID, &msgID))
	w := e.serve("/mailin/{id}/attachment/{aid}", e.h.MailinAttachment, e.req("GET", "/mailin/"+msgID+"/attachment/"+attID, reviewer, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("gesperrter Anhang: %d", w.Code)
	}
}

func TestMailinReviewRightsIntegration(t *testing.T) {
	e := newMailinEnv(t, true)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	e.g.add("r1", "<r1@x>", "fremd"+e.sfx+"@firma.de", "Hilfe", "Bitte kommen", pass,
		fakeAtt{ID: "c1", Name: "foto.pdf", Type: "application/pdf", Data: []byte("%PDF-1.4 foto")})
	e.poll()
	var msgID, attID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mailin_messages WHERE mailbox_id = $1::uuid`, e.mbID).Scan(&msgID))
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mailin_attachments WHERE message_id = $1::uuid`, msgID).Scan(&attID))

	nobody := e.person("mailnone")
	deptOnly := e.person("maildept", permMailinReview+"@"+e.dA)
	brokerOnly := e.person("mailbrk")
	reviewer := e.person("mailrev", permMailinReview)
	adminOnly := e.person("mailadm", permMailinAdmin)
	e.exec(`UPDATE users SET broker_mail = true WHERE id = ANY($1::uuid[])`, []string{brokerOnly, reviewer})
	t.Cleanup(func() { _, _ = e.pool.Exec(context.Background(), `UPDATE users SET broker_mail = false WHERE id = ANY($1::uuid[])`, []string{brokerOnly, reviewer}) })
	e.warm()

	// Prüfliste: nur mit dem Recht überall
	for name, uid := range map[string]string{"ohne Recht": nobody, "nur Abteilung": deptOnly, "nur Broker-Haken": brokerOnly} {
		if w := e.serve("/mailin", e.h.MailinPage, e.req("GET", "/mailin", uid, nil)); w.Code != http.StatusForbidden {
			t.Fatalf("%s: Prüfliste %d", name, w.Code)
		}
		w := e.serve("/mailin/{id}/ticket", e.h.MailinDecide("ticket"), e.req("POST", "/mailin/"+msgID+"/ticket", uid, url.Values{}))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: Entscheidung %d", name, w.Code)
		}
		if w := e.serve("/mailin/{id}/attachment/{aid}", e.h.MailinAttachment, e.req("GET", "/mailin/"+msgID+"/attachment/"+attID, uid, nil)); w.Code != http.StatusForbidden {
			t.Fatalf("%s: Anhang %d", name, w.Code)
		}
	}
	// Bereichsadministrator (mailin.admin) hat alle Rechte des Bereichs: Prüfliste und Einrichtung öffnen sich
	if w := e.serve("/mailin", e.h.MailinPage, e.req("GET", "/mailin", adminOnly, nil)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Hilfe") {
		t.Fatalf("Administrator: Prüfliste %d", w.Code)
	}
	if w := e.serve("/mailin/settings", e.h.MailinSettingsPage, e.req("GET", "/mailin/settings", adminOnly, nil)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), e.box) {
		t.Fatalf("Administrator: Einrichtung %d", w.Code)
	}
	// Einrichtung: nur mailin.admin überall
	for name, uid := range map[string]string{"Prüfer": reviewer, "ohne Recht": nobody} {
		if w := e.serve("/mailin/settings", e.h.MailinSettingsPage, e.req("GET", "/mailin/settings", uid, nil)); w.Code != http.StatusForbidden {
			t.Fatalf("%s: Einrichtung %d", name, w.Code)
		}
		if w := e.serve("/mailin/settings/{id}/delete", e.h.MailinSettingsAction("delete"), e.req("POST", "/mailin/settings/"+e.mbID+"/delete", uid, url.Values{})); w.Code != http.StatusForbidden {
			t.Fatalf("%s: Löschen %d", name, w.Code)
		}
	}
	if e.count(`SELECT count(*) FROM mailin_mailboxes WHERE id = $1::uuid`, e.mbID) != 1 {
		t.Fatal("Postfach ohne Recht gelöscht")
	}
	// Torwächter: dieselben Wege sind in gateRules mit dem Recht „überall“ eingetragen
	for path, perm := range map[string]string{
		"/mailin/" + msgID + "/ticket":             permMailinReview,
		"/mailin/" + msgID + "/block":              permMailinReview,
		"/mailin/settings":                         permMailinAdmin,
		"/mailin/settings/" + e.mbID + "/testmail": permMailinAdmin,
	} {
		_, got, ref, _, hit := matchGate("POST", path)
		if !hit || got != perm || ref != gateEverywhere {
			t.Fatalf("gateRules %s: %v %q %q", path, hit, got, ref)
		}
	}

	// Prüfer legt aus der Mail ein Ticket an: Fremder als Meldender, geprüfter Anhang kommt mit
	w := e.serve("/mailin/{id}/ticket", e.h.MailinDecide("ticket"), e.req("POST", "/mailin/"+msgID+"/ticket", reviewer, url.Values{}))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("Ticket anlegen: %d %s", w.Code, w.Body.String())
	}
	var tid, st string
	e.must(e.pool.QueryRow(e.ctx, `SELECT ref_id::text, status FROM mailin_messages WHERE id = $1::uuid`, msgID).Scan(&tid, &st))
	if st != "created" {
		t.Fatalf("Status %s", st)
	}
	var by, rep, origin string
	e.must(e.pool.QueryRow(e.ctx, `SELECT created_by::text, COALESCE(reporter_name, ''), origin FROM tickets WHERE id = $1::uuid`, tid).Scan(&by, &rep, &origin))
	if by != reviewer || !strings.Contains(rep, "fremd"+e.sfx+"@firma.de") || origin != "mail" {
		t.Fatalf("Ersteller %q Meldender %q Herkunft %q", by, rep, origin)
	}
	if e.count(`SELECT count(*) FROM attachments WHERE ref_type = 'ticket' AND ref_id = $1::uuid AND filename = 'foto.pdf'`, tid) != 1 {
		t.Fatal("geprüfter Anhang nicht am Ticket")
	}
	// zweite Entscheidung zur selben Mail: abgewiesen, nichts doppelt
	w = e.serve("/mailin/{id}/fault", e.h.MailinDecide("fault"), e.req("POST", "/mailin/"+msgID+"/fault", reviewer, url.Values{}))
	if w.Code != http.StatusConflict {
		t.Fatalf("zweite Entscheidung: %d", w.Code)
	}
	if e.count(`SELECT count(*) FROM faults f JOIN mailin_messages m ON m.ref_id = f.id WHERE m.id = $1::uuid`, msgID) != 0 {
		t.Fatal("zweiter Vorgang aus derselben Mail")
	}
	// Anhang der Prüfliste: nur als Download, nie inline
	w = e.serve("/mailin/{id}/attachment/{aid}", e.h.MailinAttachment, e.req("GET", "/mailin/"+msgID+"/attachment/"+attID, reviewer, nil))
	if w.Code != http.StatusOK || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("Download: %d %v", w.Code, w.Header())
	}
}

func TestMailinBlockAndRecipientsIntegration(t *testing.T) {
	e := newMailinEnv(t, false)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	spam := "spam" + e.sfx + "@firma.de"
	e.g.add("s1", "<s1@x>", spam, "Angebot", "kaufen", pass)
	e.poll()
	var msgID string
	e.must(e.pool.QueryRow(e.ctx, `SELECT id::text FROM mailin_messages WHERE mailbox_id = $1::uuid`, e.mbID).Scan(&msgID))
	reviewer := e.person("mailrev2", permMailinReview)
	e.warm()
	w := e.serve("/mailin/{id}/block", e.h.MailinDecide("block"), e.req("POST", "/mailin/"+msgID+"/block", reviewer, url.Values{}))
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sperren: %d", w.Code)
	}
	if e.count(`SELECT count(*) FROM mailin_blocked WHERE address = $1`, spam) != 1 {
		t.Fatal("Absender nicht gesperrt")
	}
	if e.count(`SELECT count(*) FROM mailin_messages WHERE id = $1::uuid AND status = 'discarded' AND body = ''`, msgID) != 1 {
		t.Fatal("Mail nicht verworfen")
	}
	// eine neue Mail desselben Absenders wird verworfen
	e.g.add("s2", "<s2@x>", spam, "Noch ein Angebot", "kaufen", pass)
	e.poll()
	if st, why := e.status("<s2@x>"); st != "discarded" || why != "blocked" {
		t.Fatalf("gesperrter Absender: %s/%s", st, why)
	}

	// Benachrichtigung: erst die Broker für den E-Mail-Eingang (mit Recht), dann Tickets/Störungen; der Haken allein zählt nicht
	e.exec(`UPDATE users SET broker_mail = false WHERE broker_mail`) // Reste anderer Läufe (Benutzer mit Vorgängen bleiben stehen)
	brokerNoRight := e.person("mailbnr")
	brokerRight := e.person("mailbr", permMailinReview)
	ticketBroker := e.person("mailtb", permMailinReview)
	e.exec(`UPDATE users SET broker_mail = true WHERE id = ANY($1::uuid[])`, []string{brokerNoRight, brokerRight})
	e.exec(`UPDATE users SET broker_tickets = true WHERE id = $1::uuid`, ticketBroker)
	e.warm()
	got := e.h.mailinRecipients(e.ctx)
	has := func(id string) bool {
		for _, g := range got {
			if g == id {
				return true
			}
		}
		return false
	}
	if !has(brokerRight) || has(brokerNoRight) || has(ticketBroker) {
		t.Fatalf("Empfänger: %v (Broker mit Recht %s, ohne Recht %s, Ticket-Broker %s)", got, brokerRight, brokerNoRight, ticketBroker)
	}
	e.exec(`UPDATE users SET broker_mail = false WHERE id = ANY($1::uuid[])`, []string{brokerNoRight, brokerRight})
	got = e.h.mailinRecipients(e.ctx)
	if !has(ticketBroker) {
		t.Fatalf("ohne Mail-Broker sollen die Ticket-Broker benachrichtigt werden: %v", got)
	}
}

func TestMailinRateLimitIntegration(t *testing.T) {
	e := newMailinEnv(t, false)
	e.exec(`UPDATE mailin_mailboxes SET per_sender_hour = 2 WHERE id = $1::uuid`, e.mbID)
	var err error
	e.mb, err = e.h.mailinMailboxByID(e.ctx, e.mbID)
	e.must(err)
	pass := [][2]string{{"Authentication-Results", mailinPass}}
	for i, id := range []string{"<q1@x>", "<q2@x>", "<q3@x>", "<q4@x>"} {
		e.g.add("q"+string(rune('1'+i)), id, e.knownAd, "Meldung "+id, "x", pass)
	}
	e.poll()
	if n := e.count(`SELECT count(*) FROM mailin_messages WHERE mailbox_id = $1::uuid AND status = 'created'`, e.mbID); n != 2 {
		t.Fatalf("angelegt: %d", n)
	}
	if n := e.count(`SELECT count(*) FROM mailin_messages WHERE mailbox_id = $1::uuid AND status = 'discarded' AND reason = 'rate'`, e.mbID); n != 2 {
		t.Fatalf("wegen Limit verworfen: %d", n)
	}
}
