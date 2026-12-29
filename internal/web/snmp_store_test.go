package web

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"pdh/internal/integrations/snmp"
	"pdh/internal/modules/it/netsync"
)

// snmpOpenListOf: Kennzeichen der Geräteliste, die das Formular eines Profils gerade zeigt.
func snmpOpenListOf(h *Handler, ctx context.Context, id string) (string, error) {
	all, err := h.snmpTargets(ctx)
	if err != nil {
		return "", err
	}
	var own []SNMPTarget
	for _, t := range all {
		if t.ProfileID == id {
			own = append(own, t)
		}
	}
	return snmpOpenList(own), nil
}

// snmpUpdateNow ändert ein Profil auf seinem aktuellen Stand – wie ein frisch geöffnetes Formular
// mit bestätigter Geräteliste.
func snmpUpdateNow(h *Handler, ctx context.Context, id string, in SNMPProfileInput) error {
	list, err := h.snmpProfiles(ctx)
	if err != nil {
		return err
	}
	for _, p := range list {
		if p.ID == id {
			in.Stand = p.Stand()
		}
	}
	if in.OpenList, err = snmpOpenListOf(h, ctx, id); err != nil {
		return err
	}
	in.OpenOK = true
	return h.snmpProfileUpdate(ctx, id, in)
}

// Ein benutztes v3-Profil wird nur mit Bestätigung genau der gezeigten Adressen zu v1/v2c – auch
// wenn jemand ohne system.snmp gerade eine Adresse ändert.
func TestSNMPOpenConfirm(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	h := e.h
	in := SNMPProfileInput{Name: "Switches", Mode: snmp.ModeV2c, Community: "Gemeinde-3"}
	stand := func() string {
		list, err := h.snmpProfiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			if p.ID == e.profile {
				in.Name = p.Name
				return p.Stand()
			}
		}
		t.Fatal("Profil fehlt")
		return ""
	}
	dev, err := h.snmpTargetCreate(ctx, "10.78.6.1", 0, e.profile, "", false)
	if err != nil {
		t.Fatal(err)
	}
	shown, err := snmpOpenListOf(h, ctx, e.profile)
	if err != nil {
		t.Fatal(err)
	}
	refused := func(what string, list string, ok bool, want error) {
		t.Helper()
		in.Stand, in.OpenList, in.OpenOK = stand(), list, ok
		err := h.snmpProfileUpdate(ctx, e.profile, in)
		if !errors.Is(err, want) || snmpErrField(err) != "open_ok" {
			t.Errorf("%s: %v (Feld %q)", what, err, snmpErrField(err))
		}
		if cfg, err := h.snmpProfileConfig(ctx, e.profile, "10.78.6.1", 161); err != nil || cfg.Mode != snmp.ModeV3Priv {
			t.Fatalf("%s: Profil verändert: Art %q, %v", what, cfg.Mode, err)
		}
	}
	refused("ohne Angabe", "", false, errSNMPNeedOpenOK)
	refused("Haken ohne Liste", "", true, errSNMPNeedOpenOK)
	refused("Liste ohne Haken", shown, false, errSNMPNeedOpenOK)
	if err := h.snmpTargetUpdate(ctx, dev, "10.78.6.1", 1161, e.profile, false); err != nil {
		t.Fatal(err)
	}
	refused("Port geändert", shown, true, errSNMPOpenListNew)
	if err := h.snmpTargetUpdate(ctx, dev, "10.78.6.1", 161, e.profile, false); err != nil {
		t.Fatal(err)
	}
	second, err := h.snmpTargetCreate(ctx, "10.78.6.2", 0, e.profile, "", false)
	if err != nil {
		t.Fatal(err)
	}
	refused("Gerät dazugekommen", shown, true, errSNMPOpenListNew)
	if err := h.snmpTargetRemove(ctx, second); err != nil {
		t.Fatal(err)
	}

	// „Abfrage aus“ gezeigt, inzwischen eingeschaltet: Die alte Bestätigung gilt nicht mehr.
	if err := h.snmpTargetSetEnabled(ctx, dev, false); err != nil {
		t.Fatal(err)
	}
	off, err := snmpOpenListOf(h, ctx, e.profile)
	if err != nil {
		t.Fatal(err)
	}
	refused("ausgeschaltet", shown, true, errSNMPOpenListNew)
	if err := h.snmpTargetSetEnabled(ctx, dev, true); err != nil {
		t.Fatal(err)
	}
	refused("eingeschaltet", off, true, errSNMPOpenListNew)

	// Die Adresse ändert sich, während gespeichert wird: Das Speichern wartet und sieht die neue.
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := snmpModeLock(ctx, tx, e.profile); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE it_snmp_targets SET host = '10.78.6.9' WHERE id = $1::uuid`, dev); err != nil {
		t.Fatal(err)
	}
	in.Stand, in.OpenList, in.OpenOK = stand(), shown, true
	racing, got := in, make(chan error, 1)
	go func() { got <- h.snmpProfileUpdate(ctx, e.profile, racing) }()
	select {
	case err := <-got:
		t.Fatalf("nicht gewartet: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, errSNMPOpenListNew) {
		t.Errorf("Adresse gleichzeitig geändert: %v", err)
	}

	stand()
	if err := snmpUpdateNow(h, ctx, e.profile, in); err != nil {
		t.Fatalf("bestätigt: %v", err)
	}
	// schon offen oder unbenutzt: keine Rückfrage
	in.Mode, in.Community, in.OpenList, in.OpenOK, in.Stand = snmp.ModeV1, "", "", false, stand()
	if err := h.snmpProfileUpdate(ctx, e.profile, in); err != nil {
		t.Errorf("v2c auf v1: %v", err)
	}
	if err := h.snmpTargetRemove(ctx, dev); err != nil {
		t.Fatal(err)
	}
	if err := snmpUpdateNow(h, ctx, e.profile, SNMPProfileInput{Name: in.Name, Mode: snmp.ModeV3NoAuth, User: "leser"}); err != nil {
		t.Fatal(err)
	}
	in.Mode, in.Community, in.Stand = snmp.ModeV2c, "Gemeinde-4", stand()
	if err := h.snmpProfileUpdate(ctx, e.profile, in); err != nil {
		t.Errorf("unbenutztes Profil: %v", err)
	}
}

// Während ein Profil gespeichert wird, wartet jeder Weg, der die Abfrage eines seiner Geräte ein- oder ausschaltet.
func TestSNMPEnabledWaitsForProfile(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	dev, err := e.h.snmpTargetCreate(ctx, "10.78.6.21", 0, e.profile, "", false)
	if err != nil {
		t.Fatal(err)
	}
	block := func() error {
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := netsync.Block(ctx, tx, "snmp", dev, "", "Sperrprobe", pdhSystemUserID, "x"); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	allow := func() error {
		var id string
		if err := e.pool.QueryRow(ctx, `SELECT id::text FROM it_net_blocked WHERE source = 'snmp' AND external_id = $1`, dev).Scan(&id); err != nil {
			return err
		}
		_, err := (&netsync.Store{DB: e.pool, SystemUserID: pdhSystemUserID}).Allow(ctx, id)
		return err
	}
	for _, c := range []struct {
		what string
		do   func() error
		on   bool // danach
	}{
		{"ausschalten", func() error { return e.h.snmpTargetSetEnabled(ctx, strings.ToUpper(dev), false) }, false},
		{"einschalten", func() error { return e.h.snmpTargetSetEnabled(ctx, dev, true) }, true},
		{"Gerät gelöscht und gesperrt", block, false},
		{"wieder zugelassen", allow, true},
	} {
		tx, err := e.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `SELECT 1 FROM it_snmp_profiles WHERE id = $1::uuid FOR UPDATE`, e.profile); err != nil {
			t.Fatal(err)
		}
		got := make(chan error, 1)
		go func() { got <- c.do() }()
		select {
		case err := <-got:
			t.Errorf("%s: nicht gewartet: %v", c.what, err)
			got <- err
		case <-time.After(300 * time.Millisecond):
		}
		_ = tx.Rollback(ctx)
		if err := <-got; err != nil {
			t.Fatalf("%s: %v", c.what, err)
		}
		if on := e.target(dev).Enabled; on != c.on {
			t.Errorf("%s: eingeschaltet %v", c.what, on)
		}
	}
}

// Ein altes Formular ändert nichts mehr: Sonst würde es eine inzwischen sichere Art
// zurückstufen und die neuen Kennwörter löschen.
func TestSNMPStoreStaleForm(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	id, err := e.h.snmpProfileCreate(ctx, SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV3NoAuth, User: "pdh"})
	if err != nil {
		t.Fatal(err)
	}
	stand := func() string {
		list, _ := e.h.snmpProfiles(ctx)
		for _, p := range list {
			if p.ID == id {
				return p.Stand()
			}
		}
		return ""
	}
	old := stand()
	safe := SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV3Priv, User: "pdh", AuthProto: "sha256", AuthPass: snmpTestAuth, PrivProto: "aes128", PrivPass: snmpTestPriv, Stand: old}
	if err := e.h.snmpProfileUpdate(ctx, id, safe); err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{old, ""} {
		if err := e.h.snmpProfileUpdate(ctx, id, SNMPProfileInput{Name: "Umbenannt", Mode: snmp.ModeV3NoAuth, User: "pdh", Stand: st}); !errors.Is(err, errSNMPStale) {
			t.Errorf("Stand %q: %v", st, err)
		}
	}
	if cfg, err := e.h.snmpProfileConfig(ctx, id, "10.78.0.1", 161); err != nil || cfg.Mode != snmp.ModeV3Priv || cfg.AuthPass != snmpTestAuth || cfg.PrivPass != snmpTestPriv {
		t.Errorf("Profil zurückgestuft: Art %q, %v", cfg.Mode, err)
	}
	if stand() == old {
		t.Error("Stand nach dem Ändern unverändert")
	}
}

// Die Community geht bei v1/v2c im Klartext an die Adresse: Ohne das Recht für die Profile
// (mayOpen = false) lässt sich nichts auf eine neue Adresse richten – alles andere geht.
func TestSNMPOpenProfileNeedsRight(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	h := e.h
	open1, err := h.snmpProfileCreate(ctx, SNMPProfileInput{Name: "Offen 1", Mode: snmp.ModeV2c, Community: "Gemeinde-1"})
	if err != nil {
		t.Fatal(err)
	}
	open2, err := h.snmpProfileCreate(ctx, SNMPProfileInput{Name: "Offen 2", Mode: snmp.ModeV1, Community: "Gemeinde-2"})
	if err != nil {
		t.Fatal(err)
	}
	refused := func(what string, err error, field string) {
		t.Helper()
		if text, ok := snmpUserText(err); !ok || !strings.Contains(text, "SNMP-Zugangsprofile verwalten") || snmpErrField(err) != field {
			t.Errorf("%s: %v (Feld %q)", what, err, snmpErrField(err))
		}
	}
	for _, p := range []string{open1, open2} {
		_, err := h.snmpTargetCreate(ctx, "10.78.9.9", 4444, p, "", false)
		refused("aufnehmen", err, "profile")
		_, err = h.snmpCheck(ctx, "10.78.9.9", 4444, p, false)
		refused("prüfen vor dem Speichern", err, "profile")
	}
	if n := len(e.net.cfgs); n != 0 {
		t.Errorf("%d Anfragen trotz Ablehnung", n)
	}
	safe, err := h.snmpTargetCreate(ctx, "10.78.9.1", 0, e.profile, "", false)
	if err != nil {
		t.Fatalf("v3-Gerät aufnehmen: %v", err)
	}
	refused("v3-Gerät auf v2c", h.snmpTargetUpdate(ctx, safe, "10.78.9.1", 161, open1, false), "profile")
	if err := h.snmpTargetUpdate(ctx, safe, "10.78.9.2", 1161, e.profile, false); err != nil {
		t.Errorf("v3-Gerät ändern: %v", err)
	}
	dev, err := h.snmpTargetCreate(ctx, "10.78.9.3", 0, open1, "", true)
	if err != nil {
		t.Fatal(err)
	}
	refused("Adresse", h.snmpTargetUpdate(ctx, dev, "10.78.9.9", 161, open1, false), "host")
	refused("Port", h.snmpTargetUpdate(ctx, dev, "10.78.9.3", 4444, open1, false), "port")
	refused("anderes offenes Profil", h.snmpTargetUpdate(ctx, dev, "10.78.9.3", 161, open2, false), "profile")
	refused("Adresse zusammen mit v3-Profil", h.snmpTargetUpdate(ctx, dev, "10.78.9.9", 161, e.profile, false), "host")
	if tg := e.target(dev); tg.Host != "10.78.9.3" || tg.Port != 161 || tg.ProfileID != open1 {
		t.Errorf("abgelehnte Änderung gespeichert: %+v", tg)
	}
	// frei: unverändert speichern, ein- und ausschalten, das gespeicherte Gerät prüfen, auf v3 wechseln
	if err := h.snmpTargetUpdate(ctx, dev, "10.78.9.3", 0, open1, false); err != nil {
		t.Errorf("unverändert speichern: %v", err)
	}
	if err := h.snmpTargetSetEnabled(ctx, dev, false); err != nil {
		t.Error(err)
	}
	if _, err := h.snmpTargetCheck(ctx, dev); snmp.Classify(err) != snmp.KindTimeout {
		t.Errorf("gespeichertes Gerät prüfen: %v", err)
	}
	if err := h.snmpTargetUpdate(ctx, dev, "10.78.9.3", 161, e.profile, false); err != nil {
		t.Errorf("auf v3 wechseln: %v", err)
	}
}

// Während ein Profil auf v2c umgestellt wird, wartet das Aufnehmen und sieht danach die neue Art.
func TestSNMPOpenProfileRace(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	tx, err := e.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE it_snmp_profiles SET mode = 'v2c' WHERE id = $1::uuid`, e.profile); err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		_, err := e.h.snmpTargetCreate(ctx, "10.78.9.9", 0, e.profile, "", false)
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("nicht gewartet: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, errSNMPOpenProfile) {
		t.Errorf("nach der Umstellung: %v", err)
	}
}

// Profile: Kennwörter nur verschlüsselt, leer = unverändert, Name eindeutig, Löschen nur
// ohne Geräte.
func TestSNMPStoreProfiles(t *testing.T) {
	e := newSNMPEnv(t) // legt das Profil „Switches“ an
	ctx := context.Background()
	h, pool := e.h, e.pool

	secrets := func(id string) (auth, priv string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT auth_secret_enc, priv_secret_enc FROM it_snmp_profiles WHERE id = $1::uuid`, id).Scan(&auth, &priv); err != nil {
			t.Fatal(err)
		}
		return
	}
	plain := func(enc string) string {
		t.Helper()
		s, err := decryptSecret(h.pkiKey(), enc)
		if err != nil {
			t.Fatalf("nicht entschlüsselbar: %v", err)
		}
		return s
	}
	auth0, priv0 := secrets(e.profile)
	for _, enc := range []string{auth0, priv0} {
		if !strings.HasPrefix(enc, "v1:") || strings.Contains(enc, "Test-") {
			t.Errorf("Kennwort nicht verschlüsselt abgelegt: %q", enc)
		}
	}
	if plain(auth0) != snmpTestAuth || plain(priv0) != snmpTestPriv {
		t.Error("Kennwörter nicht wiederherstellbar")
	}
	// Kein Kennwort in irgendeiner Spalte der Tabelle im Klartext.
	var leaks int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM it_snmp_profiles p WHERE p::text LIKE '%' || $1 || '%' OR p::text LIKE '%' || $2 || '%'`,
		snmpTestAuth, snmpTestPriv).Scan(&leaks)
	if leaks != 0 {
		t.Error("Kennwort steht lesbar in der Tabelle")
	}

	// Ändern ohne Kennwörter: beide bleiben, wie sie sind.
	in := SNMPProfileInput{Name: " Switches Halle ", User: "pdh2", AuthProto: "sha512", PrivProto: "aes256"}
	if err := snmpUpdateNow(h, ctx, e.profile, in); err != nil {
		t.Fatalf("Ändern ohne Kennwort: %v", err)
	}
	if a, p := secrets(e.profile); a != auth0 || p != priv0 {
		t.Error("leeres Kennwort hat das gespeicherte verändert")
	}
	list, err := h.snmpProfiles(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("Profile: %v %v", list, err)
	}
	if p := list[0]; p.ID != e.profile || p.Name != "Switches Halle" || p.User != "pdh2" || p.AuthProto != "sha512" || p.PrivProto != "aes256" || p.Targets != 0 {
		t.Errorf("Profil: %+v", p)
	}
	// Nur das Anmelde-Kennwort neu: das andere bleibt.
	in.AuthPass = "Neues-Auth-9876"
	if err := snmpUpdateNow(h, ctx, e.profile, in); err != nil {
		t.Fatal(err)
	}
	if a, p := secrets(e.profile); plain(a) != "Neues-Auth-9876" || p != priv0 {
		t.Error("nur das Anmelde-Kennwort sollte sich ändern")
	}
	if cfg, err := h.snmpProfileConfig(ctx, e.profile, "10.78.0.1", 161); err != nil || cfg.AuthPass != "Neues-Auth-9876" || cfg.PrivPass != snmpTestPriv ||
		cfg.User != "pdh2" || strings.Contains(cfg.String(), "Neues-Auth") {
		t.Errorf("Zugang aus dem Profil: %v %v", cfg, err)
	}

	// Ungültige Eingaben: Klartext für Anwender, nichts gespeichert, kein Kennwort im Text.
	good := SNMPProfileInput{Name: "Drucker", User: "pdh", AuthProto: "sha256", AuthPass: snmpTestAuth, PrivProto: "aes128", PrivPass: snmpTestPriv}
	for what, mod := range map[string]func(*SNMPProfileInput){
		"ohne Name":            func(p *SNMPProfileInput) { p.Name = "  " },
		"Name zu lang":         func(p *SNMPProfileInput) { p.Name = strings.Repeat("ä", 81) },
		"ohne Benutzer":        func(p *SNMPProfileInput) { p.User = "" },
		"MD4":                  func(p *SNMPProfileInput) { p.AuthProto = "md4" },
		"3DES":                 func(p *SNMPProfileInput) { p.PrivProto = "3des" },
		"kurzes Kennwort":      func(p *SNMPProfileInput) { p.AuthPass = "kurz123" },
		"ohne Verschlüsselung": func(p *SNMPProfileInput) { p.PrivPass = "" },
		"gleicher Name":        func(p *SNMPProfileInput) { p.Name = "SWITCHES halle" },
	} {
		p := good
		mod(&p)
		_, err := h.snmpProfileCreate(ctx, p)
		text, user := snmpUserText(err)
		if err == nil || !user || text == "" || strings.Contains(text, snmpTestAuth) || strings.Contains(text, snmpTestPriv) {
			t.Errorf("%s: %v (Klartext %q, %v)", what, err, text, user)
		}
	}
	if _, err := h.snmpProfileCreate(ctx, SNMPProfileInput{Name: "switches HALLE", User: "x", AuthProto: "sha1", AuthPass: snmpTestAuth,
		PrivProto: "aes128", PrivPass: snmpTestPriv}); !errors.Is(err, errSNMPNameTaken) {
		t.Errorf("gleicher Name in anderer Schreibweise: %v", err)
	}
	other, err := h.snmpProfileCreate(ctx, good)
	if err != nil {
		t.Fatal(err)
	}
	if err := snmpUpdateNow(h, ctx, other, SNMPProfileInput{Name: "Switches Halle", User: "pdh", AuthProto: "sha256", PrivProto: "aes128"}); !errors.Is(err, errSNMPNameTaken) {
		t.Errorf("Umbenennen auf vorhandenen Namen: %v", err)
	}
	if err := snmpUpdateNow(h, ctx, other, SNMPProfileInput{Name: "Drucker", User: "pdh", AuthProto: "sha256", AuthPass: "kurz", PrivProto: "aes128"}); err == nil {
		t.Error("zu kurzes neues Kennwort angenommen")
	}
	if n := h.snmpProfileCount(ctx); n != 2 {
		t.Errorf("%d Profile, erwartet 2", n)
	}

	// Löschen: scheitert verständlich, solange ein Gerät das Profil nutzt.
	tid, err := h.snmpTargetCreate(ctx, "10.78.0.1", 0, e.profile, "", true)
	if err != nil {
		t.Fatal(err)
	}
	err = h.snmpProfileDelete(ctx, e.profile)
	if text, user := snmpUserText(err); !errors.Is(err, errSNMPProfileInUse) || !user || !strings.Contains(text, "noch von Geräten benutzt") {
		t.Errorf("Löschen eines benutzten Profils: %v", err)
	}
	if n := h.snmpProfileCount(ctx); n != 2 {
		t.Error("benutztes Profil wurde gelöscht")
	}
	if list, _ := h.snmpProfiles(ctx); len(list) != 2 || list[1].Targets != 1 {
		t.Errorf("Zahl der Geräte am Profil: %+v", list)
	}
	if err := h.snmpTargetRemove(ctx, tid); err != nil {
		t.Fatal(err)
	}
	if err := h.snmpProfileDelete(ctx, e.profile); err != nil {
		t.Errorf("Löschen ohne Geräte: %v", err)
	}
	if err := h.snmpProfileDelete(ctx, e.profile); !errors.Is(err, errSNMPNotFound) {
		t.Errorf("zweites Löschen: %v", err)
	}
	if err := snmpUpdateNow(h, ctx, "kein-uuid", good); !errors.Is(err, errSNMPNotFound) {
		t.Errorf("ungültige ID: %v", err)
	}
	// Programmfehler sind kein Klartext für Anwender.
	if _, user := snmpUserText(errors.New("pq: kaputt")); user {
		t.Error("Datenbankfehler als Anwendertext ausgegeben")
	}
}

// Art der Abfrage: Vorgabe authPriv; die Community liegt nur verschlüsselt; ein Wechsel löscht,
// was die neue Art nicht braucht, und verlangt, was fehlt.
func TestSNMPStoreModes(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	h, pool := e.h, e.pool
	const community = "Geheime-Gemeinde-42"
	type row struct{ mode, user, com, authP, auth, privP, priv string }
	read := func(id string) (r row) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT mode, username, community_enc, auth_proto, auth_secret_enc, priv_proto, priv_secret_enc
			FROM it_snmp_profiles WHERE id = $1::uuid`, id).Scan(&r.mode, &r.user, &r.com, &r.authP, &r.auth, &r.privP, &r.priv); err != nil {
			t.Fatal(err)
		}
		return
	}
	if r := read(e.profile); r.mode != snmp.ModeV3Priv || r.com != "" || r.auth == "" || r.priv == "" {
		t.Errorf("ohne Angabe der Art: %+v", r)
	}
	// Ein Profil, wie es vor der Migration entstand (ohne die neuen Spalten)
	var alt string
	if err := pool.QueryRow(ctx, `INSERT INTO it_snmp_profiles (name, username, auth_proto, auth_secret_enc, priv_proto, priv_secret_enc)
		SELECT 'Bestand', username, auth_proto, auth_secret_enc, priv_proto, priv_secret_enc FROM it_snmp_profiles WHERE id = $1::uuid RETURNING id::text`, e.profile).Scan(&alt); err != nil {
		t.Fatal(err)
	}
	if cfg, err := h.snmpProfileConfig(ctx, alt, "10.78.0.1", 161); err != nil || cfg.Mode != snmp.ModeV3Priv || cfg.AuthPass != snmpTestAuth || cfg.PrivPass != snmpTestPriv || cfg.Community != "" {
		t.Errorf("Bestandsprofil: %v %v", cfg, err)
	}

	in := SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV1, Community: community, User: "überzählig", AuthProto: "sha256", AuthPass: snmpTestAuth}
	id, err := h.snmpProfileCreate(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	r := read(id)
	if r.mode != snmp.ModeV1 || !strings.HasPrefix(r.com, "v1:") || strings.Contains(r.com, community) || r.user+r.authP+r.auth+r.privP+r.priv != "" {
		t.Errorf("v1: %+v", r)
	}
	cfg, err := h.snmpProfileConfig(ctx, id, "10.78.0.1", 161)
	if err != nil || cfg.Community != community || cfg.Mode != snmp.ModeV1 {
		t.Fatalf("Zugang: %v %v", cfg, err)
	}
	sec := snmpProfileSecrets{Name: "Alt", Mode: snmp.ModeV1, community: community, authPass: "abc-geheim"}
	if s := fmt.Sprintf("%v %+v %#v %v %#v", sec, sec, sec, cfg, cfg); strings.Contains(s, community) || strings.Contains(s, "abc-geheim") {
		t.Errorf("Geheimnis in der Ausgabe: %s", s)
	}

	// v1 → v2c: Community bleibt, leeres Feld heißt unverändert
	if err := snmpUpdateNow(h, ctx, id, SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV2c}); err != nil {
		t.Fatal(err)
	}
	if n := read(id); n.mode != snmp.ModeV2c || n.com != r.com {
		t.Errorf("v2c: %+v", n)
	}
	// v2c → v3: fehlende Kennwörter werden verlangt, nichts ändert sich
	err = snmpUpdateNow(h, ctx, id, SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV3Priv, User: "pdh", AuthProto: "md5", AuthPass: "12345678", PrivProto: "des"})
	if !errors.Is(err, errSNMPNeedPriv) || snmpErrField(err) != "priv_pass" {
		t.Errorf("fehlendes Kennwort: %v (%q)", err, snmpErrField(err))
	}
	if n := read(id); n.mode != snmp.ModeV2c || n.com != r.com || n.auth != "" {
		t.Errorf("abgelehnter Wechsel hat geändert: %+v", n)
	}
	if err := snmpUpdateNow(h, ctx, id, SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV3Priv, User: "pdh", AuthProto: "md5", AuthPass: "12345678", PrivProto: "des", PrivPass: "87654321"}); err != nil {
		t.Fatal(err)
	}
	priv := read(id)
	if priv.com != "" || priv.auth == "" || priv.priv == "" || priv.authP != "md5" || priv.privP != "des" {
		t.Errorf("Wechsel auf v3: %+v", priv)
	}
	// authPriv → authNoPriv: Anmelde-Kennwort bleibt, Verschlüsselungs-Kennwort weg
	if err := snmpUpdateNow(h, ctx, id, SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV3Auth, User: "pdh", AuthProto: "md5"}); err != nil {
		t.Fatal(err)
	}
	if n := read(id); n.auth != priv.auth || n.priv != "" || n.privP != "" {
		t.Errorf("authNoPriv: %+v", n)
	}
	if err := snmpUpdateNow(h, ctx, id, SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV3NoAuth, User: "pdh"}); err != nil {
		t.Fatal(err)
	}
	if n := read(id); n.auth+n.priv+n.com+n.authP+n.privP != "" || n.user != "pdh" {
		t.Errorf("noAuthNoPriv: %+v", n)
	}
	if cfg, err := h.snmpProfileConfig(ctx, id, "10.78.0.1", 161); err != nil || cfg.Validate() != nil {
		t.Errorf("Zugang ohne Kennwort: %v %v", cfg, err)
	}
	// zurück zur Community: wieder nötig
	if err := snmpUpdateNow(h, ctx, id, SNMPProfileInput{Name: "Alt", Mode: snmp.ModeV1}); !errors.Is(err, errSNMPNeedCommunity) || snmpErrField(err) != "community" {
		t.Errorf("fehlende Community: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE it_snmp_profiles SET mode = 'v4' WHERE id = $1::uuid`, id); snmpPgCode(err) != "23514" {
		t.Errorf("unbekannte Art in der Datenbank: %v", err)
	}
}

// Geräte: Adresse nur im Haus, Port 161 als Vorgabe, eindeutig, höchstens 200.
func TestSNMPStoreTargets(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	h, pool := e.h, e.pool

	id, err := h.snmpTargetCreate(ctx, " SW-Halle1.Firma.Lan ", 0, e.profile, pdhSystemUserID, true)
	if err != nil {
		t.Fatal(err)
	}
	var by *string
	_ = pool.QueryRow(ctx, `SELECT created_by::text FROM it_snmp_targets WHERE id = $1::uuid`, id).Scan(&by)
	if tg := e.target(id); tg.Host != "sw-halle1.firma.lan" || tg.Port != 161 || !tg.Enabled || tg.ProfileID != e.profile ||
		tg.LastOK != nil || tg.LastError != "" || tg.AssetID != "" || by == nil || *by != pdhSystemUserID {
		t.Errorf("neues Gerät: %+v (angelegt von %v)", tg, by)
	}
	for what, c := range map[string]struct {
		host string
		port int
		prof string
		want error
	}{
		"schon in der Liste":     {"sw-halle1.firma.lan", 161, e.profile, errSNMPTargetTaken},
		"andere Schreibweise":    {"SW-HALLE1.firma.lan", 0, e.profile, errSNMPTargetTaken},
		"unbekanntes Profil":     {"10.78.1.9", 161, "00000000-0000-4000-8000-000000000001", errSNMPNoProfile},
		"Profil keine ID":        {"10.78.1.9", 161, "x", errSNMPNoProfile},
		"Adresse außer Haus":     {"8.8.8.8", 161, e.profile, nil},
		"Adresse des Servers":    {"127.0.0.1", 161, e.profile, nil},
		"Adresse mit Schema":     {"http://10.78.1.9", 161, e.profile, nil},
		"Adresse leer":           {"  ", 161, e.profile, nil},
		"Port zu groß":           {"10.78.1.9", 70000, e.profile, nil},
		"Port negativ":           {"10.78.1.9", -1, e.profile, nil},
		"unvollständige Adresse": {"192.168.1", 161, e.profile, nil},
	} {
		_, err := h.snmpTargetCreate(ctx, c.host, c.port, c.prof, "", true)
		text, user := snmpUserText(err)
		if err == nil || !user || text == "" || (c.want != nil && !errors.Is(err, c.want)) {
			t.Errorf("%s: %v (Klartext %q, %v)", what, err, text, user)
		}
	}
	// Derselbe Name auf anderem Port ist ein anderes Gerät.
	id2, err := h.snmpTargetCreate(ctx, "sw-halle1.firma.lan", 1161, e.profile, "", true)
	if err != nil {
		t.Fatalf("anderer Port: %v", err)
	}
	// Ändern: Adresse, Port, Profil; Kollision und ungültige Werte werden abgelehnt.
	p2 := e.mkProfile("USV")
	if err := h.snmpTargetUpdate(ctx, id2, "10.78.1.20", 0, p2, true); err != nil {
		t.Fatal(err)
	}
	if tg := e.target(id2); tg.Host != "10.78.1.20" || tg.Port != 161 || tg.ProfileName != "USV" {
		t.Errorf("geändert: %+v", tg)
	}
	if err := h.snmpTargetUpdate(ctx, id2, "sw-halle1.firma.lan", 161, p2, true); !errors.Is(err, errSNMPTargetTaken) {
		t.Errorf("Ändern auf vorhandenes Gerät: %v", err)
	}
	if err := h.snmpTargetUpdate(ctx, id2, "1.1.1.1", 161, p2, true); err == nil {
		t.Error("Ändern auf Adresse außer Haus angenommen")
	}
	if err := h.snmpTargetUpdate(ctx, e.profile, "10.78.1.21", 161, p2, true); !errors.Is(err, errSNMPNotFound) {
		t.Errorf("Ändern eines unbekannten Geräts: %v", err)
	}
	// Ein-/Ausschalten; Ausschalten leert den Fehlertext.
	if _, err := pool.Exec(ctx, `UPDATE it_snmp_targets SET last_error = 'Keine Antwort' WHERE id = $1::uuid`, id); err != nil {
		t.Fatal(err)
	}
	if err := h.snmpTargetSetEnabled(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if tg := e.target(id); tg.Enabled || tg.LastError != "" {
		t.Errorf("ausgeschaltet: %+v", tg)
	}
	if err := h.snmpTargetSetEnabled(ctx, id, true); err != nil || !e.target(id).Enabled {
		t.Errorf("eingeschaltet: %v", err)
	}
	if err := h.snmpTargetSetEnabled(ctx, p2, true); !errors.Is(err, errSNMPNotFound) {
		t.Errorf("unbekanntes Gerät: %v", err)
	}

	// Grenze: 200 Geräte.
	if _, err := pool.Exec(ctx, `INSERT INTO it_snmp_targets (host, profile_id)
		SELECT '10.79.' || (g / 250) || '.' || (g % 250 + 1), $1::uuid FROM generate_series(1, 198) g`, e.profile); err != nil {
		t.Fatal(err)
	}
	if _, err := h.snmpTargetCreate(ctx, "10.78.1.30", 161, e.profile, "", true); !errors.Is(err, errSNMPTargetLimit) {
		t.Errorf("201. Gerät: %v", err)
	}
	var n int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM it_snmp_targets`).Scan(&n)
	if n != snmpMaxTargets {
		t.Errorf("%d Geräte, erwartet %d", n, snmpMaxTargets)
	}
}

// „Prüfen“: sofortige Abfrage mit dem Zugang des Profils; gespeichert wird nichts.
func TestSNMPCheck(t *testing.T) {
	e := newSNMPEnv(t)
	ctx := context.Background()
	id, fd := e.dev("10.78.2.1", snmpSwitch("pr-a", "02:78:02:00:00:01"))
	d, err := e.h.snmpTargetCheck(ctx, id)
	if err != nil || d.Name != "pr-a" || d.Model != "XS-24" || d.Firmware != "1.2.3" || len(d.Ports) != 2 {
		t.Fatalf("Prüfen: %+v %v", d, err)
	}
	if tg := e.target(id); tg.LastOK != nil || tg.AssetID != "" {
		t.Errorf("Prüfen hat etwas gespeichert: %+v", tg)
	}
	e.set(fd, func(f *fakeSNMPDev) { f.detailErr = snmpErrAuth })
	_, err = e.h.snmpTargetCheck(ctx, id)
	if text, user := snmpUserText(err); !user || text != "Zugang abgelehnt – Profil prüfen" || snmp.Classify(err) != snmp.KindAuth {
		t.Errorf("abgelehnter Zugang: %v", err)
	}
	// vor dem Aufnehmen: Adresse, Port und Profil frei wählbar; eine Adresse ohne Gerät antwortet nicht
	if _, err := e.h.snmpCheck(ctx, "10.78.2.99", 0, e.profile, true); snmp.Classify(err) != snmp.KindTimeout {
		t.Errorf("kein Gerät: %v", err)
	}
	if _, err := e.h.snmpCheck(ctx, "8.8.8.8", 161, e.profile, true); snmp.Classify(err) != snmp.KindConfig {
		t.Errorf("Adresse außer Haus: %v", err)
	}
	if _, err := e.h.snmpCheck(ctx, "10.78.2.1", 161, "00000000-0000-4000-8000-000000000001", true); !errors.Is(err, errSNMPNoProfile) {
		t.Errorf("unbekanntes Profil: %v", err)
	}
	if _, err := e.h.snmpTargetCheck(ctx, e.profile); !errors.Is(err, errSNMPNotFound) {
		t.Errorf("unbekanntes Gerät: %v", err)
	}
}
