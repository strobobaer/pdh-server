package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"pdh/internal/integrations/cloudflare"
)

// Zugang für Cloudflare-Geräte und Kennwort-Tresor teilen sich Tunnel und Domain: Jede Pflegeseite schützt beide.

// Die DNS-Seite lässt auch den Eintrag des Tresors in Ruhe.
func TestDNSPageGuardsVault(t *testing.T) {
	e := vcNew(t)
	id := strings.Repeat("c", 32)
	e.f.records = append(e.f.records, cloudflare.Record{ID: id, Type: "CNAME", Name: vcHost, Content: "tun1.cfargotunnel.com", Proxied: true, Comment: vaultCFComment})
	n := len(e.f.records)
	send := func(v url.Values) string {
		return sshPost(e.h, e.h.CloudflareDNSWeb, "/admin/server-config/cloudflare/dns", v)
	}
	e.saved = vaultCF{Phase: vaultCFOpen, Host: vcHost, Tunnel: "tun1", Port: 8300}
	name := strings.TrimSuffix(vcHost, ".firma.de")
	for _, v := range []url.Values{
		{"action": {"delete"}, "id": {id}},
		{"action": {"save"}, "id": {id}, "type": {"CNAME"}, "name": {"neu"}, "content": {"tun1.cfargotunnel.com"}},
		{"action": {"save"}, "type": {"A"}, "name": {name}, "content": {"192.0.2.1"}},
	} {
		send(v)
	}
	if len(e.f.records) != n || e.f.records[n-1].Name != vcHost || e.f.records[n-1].Comment != vaultCFComment {
		t.Fatalf("Eintrag des Tresors verändert: %+v", e.f.records)
	}
	// Ist der Zugang zu, bleibt ein interner Eintrag für den Tresor möglich
	e.saved = vaultCF{}
	send(url.Values{"action": {"save"}, "type": {"A"}, "name": {name}, "content": {"192.0.2.1"}})
	if len(e.f.records) != n+1 {
		t.Error("interner Eintrag trotz geschlossenem Zugang abgelehnt")
	}
}

// Beim Zurückstellen eines alten Standes zählen die heutigen Ziele aller drei Zugänge.
func TestRestoreKeepsAllThree(t *testing.T) {
	raw, _ := json.Marshal(warpState{AUD: "aud1"})
	ours := func(p string) []cloudflare.Ingress {
		w := cloudflare.Ingress{Hostname: p + "geraete.firma.de", Service: "http://localhost:8090", OriginRequest: cloudflare.AccessOrigin("firma", "aud1")}
		return []cloudflare.Ingress{{Hostname: p + "ssh.firma.de", Service: "ssh://localhost:22"}, {Hostname: p + "tresor.firma.de", Service: "http://127.0.0.1:8300"}, w}
	}
	rest := cloudflare.Ingress{Service: "http_status:404"}
	names := map[string]bool{}
	for _, x := range cfRestoreKeepSSH(append(ours("alt-"), rest), append(ours("neu-"), rest), warpIngressOf(string(raw))) {
		names[x.Hostname] = true
	}
	if len(names) != 4 || !names["neu-ssh.firma.de"] || !names["neu-tresor.firma.de"] || !names["neu-geraete.firma.de"] {
		t.Errorf("zurückgestellt: %v", names)
	}
}

// Ein Name gehört nur einem der beiden Zugänge, auch wenn der andere gerade aus ist.
func TestWarpAndVaultNamesExclude(t *testing.T) {
	ctx := context.Background()
	e := vcNew(t)
	e.h.warpStore = func(*warpState) (warpState, error) { return warpState{}, nil }
	if !e.h.warpHostTaken(ctx, vcHost) || e.h.warpHostTaken(ctx, "frei.firma.de") {
		t.Error("Name des eingerichteten Tresors")
	}
	e.st.State.Name = ""
	e.saved = vaultCF{Phase: vaultCFClosing, Host: vcHost}
	if !e.h.warpHostTaken(ctx, vcHost) {
		t.Error("Name eines Zugangs, der gerade schließt")
	}
	e.saved, e.loadErr = vaultCF{}, errors.New("Datenbank weg")
	if !e.h.warpHostTaken(ctx, "frei.firma.de") {
		t.Error("nicht lesbarer Stand gilt als frei")
	}

	for what, c := range map[string]warpState{"offen": {Phase: warpOpen, Host: vcHost}, "reserviert": {Names: []string{vcHost}}} {
		e := vcNew(t)
		p := vaultPeopleState{OKAt: e.now, Org: "o", Owners: 1}
		if w := e.h.vaultCFBlock(ctx, e.st, sshHA{}, vaultCF{}, p, time.Now()); len(w) != 0 {
			t.Fatalf("schon ohne Geräte-Zugang gesperrt: %v", w)
		}
		e.h.warpStore = func(*warpState) (warpState, error) { return c, nil }
		if w := e.h.vaultCFBlock(ctx, e.st, sshHA{}, vaultCF{}, p, time.Now()); len(w) != 1 || !strings.Contains(w[0], vcHost) {
			t.Errorf("%s: Einschalten des Tresors: %v", what, w)
		}
		_, err := e.h.vaultSettings(sshReq("/", url.Values{"name": {vcHost}, "host": {"mail.example.org"}, "port": {"587"}, "security": {"starttls"},
			"user": {"u"}, "from": {"tresor@example.org"}}))
		if err == nil || !strings.Contains(err.Error(), "Cloudflare-Geräte") {
			t.Errorf("%s: Speichern des Namens: %v", what, err)
		}
	}
}
