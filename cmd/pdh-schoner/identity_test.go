package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"pdh/internal/devicesig"
	"pdh/internal/schoner"
)

const testIdentityID = "01890000-0000-7000-8000-0000000000aa"

func TestIDSecretRoundtrip(t *testing.T) {
	_, priv, err := newIDKey()
	if err != nil {
		t.Fatal(err)
	}
	s := formatIDSecret(strings.ToUpper(testIdentityID), priv)
	got, ok := parseIDSecret(s)
	if !ok || got.ID != testIdentityID || !got.Priv.Equal(priv) {
		t.Fatalf("Rundreise: %q %v", s, ok)
	}
	for _, bad := range []string{"", "pdht_altes_geheimnis", "id1.", "id1." + testIdentityID, "id1." + testIdentityID + ".kurz",
		"id2." + testIdentityID + "." + strings.Repeat("A", 43), "id1.nicht-eine-kennung." + strings.Repeat("A", 43)} {
		if _, ok := parseIDSecret(bad); ok {
			t.Errorf("%q darf nicht als Identität gelten", bad)
		}
	}
}

// Die Anmeldung trägt eine gültige Anfrage-Signatur, aber kein Geheimnis im Körper.
func TestLoginIDSigned(t *testing.T) {
	pub, priv, _ := newIDKey()
	v := devicesig.NewVerifier(func(_ context.Context, id string) (*devicesig.Identity, error) {
		if id != testIdentityID {
			return nil, nil
		}
		return &devicesig.Identity{ID: id, Art: "schoner-pc", PubCur: pub, FPCur: devicesig.Fingerprint(pub), ExpiresAt: time.Now().Add(time.Hour)}, nil
	})
	var body string
	mux := http.NewServeMux()
	mux.Handle(schoner.PathIDLogin, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, f := v.Verify(r, "schoner-pc"); f != nil {
			http.Error(w, f.Msg, f.Status)
			return
		}
		var in schoner.LoginRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		body = in.Secret
		_ = json.NewEncoder(w).Encode(schoner.LoginResponse{Pass: "ausweis"})
	}))
	c, _ := testClient(t, mux)
	lr, err := c.login(context.Background(), formatIDSecret(testIdentityID, priv), "Windows")
	if err != nil || lr.Pass != "ausweis" {
		t.Fatalf("login: %+v %v", lr, err)
	}
	if body != "" {
		t.Fatal("das Geheimnis darf nicht im Körper stehen")
	}
	// anderer Schlüssel: abgewiesen
	_, other, _ := newIDKey()
	if _, err := c.login(context.Background(), formatIDSecret(testIdentityID, other), "Windows"); !errors.Is(err, errRevoked) {
		t.Fatalf("fremder Schlüssel: %v", err)
	}
}

func TestStatusErrorsPipinet(t *testing.T) {
	cases := []struct {
		status int
		kind   string
		want   error
	}{
		{401, "zeit", errClock},
		{401, "wiederholt", errOffline},
		{401, "neustart", errOffline},
		{401, "unbekannt", errRevoked},
		{401, "gesperrt", errRevoked},
		{409, "zu-frueh", errOffline},
		{404, "", errNotFound},
		{405, "", errNotFound},
		{403, schoner.ErrCodeLocked, errLocked},
	}
	for _, tc := range cases {
		if got := statusError("login", tc.status, tc.kind); !errors.Is(got, tc.want) {
			t.Errorf("%d %q: %v, erwartet %v", tc.status, tc.kind, got, tc.want)
		}
	}
}

// Koppeln mit Identität: Schlüssel und Besitzbeweis gehen mit; bei erneutem Koppeln der Beweis der früheren Identität
// statt des Geheimnisses.
func TestPairIDSendsKeyAndPrevProof(t *testing.T) {
	var got schoner.PairRequest
	mux := http.NewServeMux()
	mux.HandleFunc(schoner.PathIDPair, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_ = json.NewEncoder(w).Encode(schoner.PairResponse{DeviceID: "dev-2", IdentityID: testIdentityID, Name: "schoner-x.pipinet", Profile: "P", ExpiresAt: 99})
	})
	c, _ := testClient(t, mux)
	_, oldPriv, _ := newIDKey()
	prevSecret := formatIDSecret("01890000-0000-7000-8000-0000000000bb", oldPriv)
	prevDev := "01890000-0000-7000-8000-0000000000cc"
	pr, err := c.pair(context.Background(), "ABCD", "PC", "Windows", prevDev, prevSecret)
	if err != nil {
		t.Fatal(err)
	}
	id, ok := parseIDSecret(pr.Secret)
	if !ok || id.ID != testIdentityID || pr.ExpiresAt != 99 {
		t.Fatalf("Antwort: %+v", pr)
	}
	pub, err := devicesig.ParsePublicKey(got.PublicKey)
	if err != nil || !devicesig.CheckProof(pub, "pair", "", got.PoP) || !pub.Equal(id.Priv.Public()) {
		t.Fatal("Schlüssel oder Besitzbeweis falsch")
	}
	if got.PrevSecret != "" || got.PrevDeviceID != prevDev || !devicesig.CheckProof(oldPriv.Public().(ed25519.PublicKey), "prev", devicesig.PrevBinding(prevDev, devicesig.Fingerprint(pub), "ABCD"), got.PrevProof) {
		t.Fatalf("Beweis der früheren Identität: %+v", got)
	}
}

// W3: Kennt das PDH den neuen Weg nicht (404), geht das Schlüsselmaterial der Identität nie an den alten Weg; mit einem
// alten Geheimnis klappt der Rückfall wie vorher.
func TestPairFallbackNeverSendsIDSecret(t *testing.T) {
	var legacy []schoner.PairRequest
	mux := http.NewServeMux()
	mux.HandleFunc(schoner.PathIDPair, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc(schoner.PathPair, func(w http.ResponseWriter, r *http.Request) {
		var in schoner.PairRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		legacy = append(legacy, in)
		_ = json.NewEncoder(w).Encode(schoner.PairResponse{DeviceID: "dev-9", Secret: "pdht_neu", Profile: "P"})
	})
	c, _ := testClient(t, mux)
	_, oldPriv, _ := newIDKey()
	idSecret := formatIDSecret("01890000-0000-7000-8000-0000000000bb", oldPriv)
	prevDev := "01890000-0000-7000-8000-0000000000cc"
	if _, err := c.pair(context.Background(), "ABCD", "PC", "Windows", prevDev, idSecret); !errors.Is(err, errNoIDWay) {
		t.Fatalf("Rückfall mit Identität: %v", err)
	}
	if len(legacy) != 0 {
		t.Fatalf("der alte Weg bekam eine Anfrage: %+v", legacy)
	}
	pr, err := c.pair(context.Background(), "ABCD", "PC", "Windows", prevDev, "pdht_altes_geheimnis")
	if err != nil || pr.Secret != "pdht_neu" || len(legacy) != 1 || legacy[0].PrevSecret != "pdht_altes_geheimnis" {
		t.Fatalf("Rückfall mit altem Geheimnis: %+v %v %+v", pr, err, legacy)
	}
}

// fakeIdentity: Verbindung für maintainIdentity.
type fakeIdentity struct {
	connector
	upgrades, renews int
	upErr, renErr    error
}

func (f *fakeIdentity) upgradeID(context.Context, string, string) (string, int64, error) {
	f.upgrades++
	if f.upErr != nil {
		return "", 0, f.upErr
	}
	_, p, _ := newIDKey()
	return formatIDSecret(testIdentityID, p), time.Now().Add(90 * 24 * time.Hour).Unix(), nil
}

func (f *fakeIdentity) renewID(context.Context, idSecret) (string, int64, error) {
	f.renews++
	if f.renErr != nil {
		return "", 0, f.renErr
	}
	_, p, _ := newIDKey()
	return formatIDSecret(testIdentityID, p), time.Now().Add(90 * 24 * time.Hour).Unix(), nil
}

func TestMaintainIdentity(t *testing.T) {
	var savedSecret string
	var saveErr error
	e := connectEnv{osInfo: "w", save: func(c config, s string) error {
		if saveErr != nil {
			return saveErr
		}
		savedSecret = s
		return nil
	}}
	yes := func() bool { return true }
	no := func() bool { return false }
	_, p, _ := newIDKey()
	idSec := formatIDSecret(testIdentityID, p)
	far := time.Now().Add(80 * 24 * time.Hour).Unix()
	near := time.Now().Add(10 * 24 * time.Hour).Unix()

	// altes Geheimnis: wird nachgerüstet und gespeichert
	f := &fakeIdentity{}
	cfg, sec, ok := maintainIdentity(context.Background(), f, e, config{}, "pdht_alt", yes)
	if !ok || f.upgrades != 1 || savedSecret != sec || cfg.IdentityUntil == 0 || !strings.HasPrefix(sec, idSecretPrefix) {
		t.Fatalf("nachrüsten: %v %+v", ok, cfg)
	}
	// Nachrüsten scheitert (außerhalb, älteres PDH): alles bleibt, kein Absturz
	f = &fakeIdentity{upErr: errOutside}
	if _, sec, ok := maintainIdentity(context.Background(), f, e, config{}, "pdht_alt", yes); ok || sec != "pdht_alt" {
		t.Fatal("bei Fehler muss alles bleiben")
	}
	// nicht speicherbar: gar nicht erst versuchen (der neue Schlüssel wäre verloren)
	f = &fakeIdentity{}
	if _, _, ok := maintainIdentity(context.Background(), f, e, config{}, "pdht_alt", no); ok || f.upgrades != 0 {
		t.Fatal("ohne Speichermöglichkeit nicht nachrüsten")
	}
	// Speichern scheitert nach dem Nachrüsten: nicht als geändert melden
	saveErr = errors.New("platte voll")
	f = &fakeIdentity{}
	if _, _, ok := maintainIdentity(context.Background(), f, e, config{}, "pdht_alt", yes); ok {
		t.Fatal("Speichern scheiterte")
	}
	saveErr = nil
	// Identität weit vor Ablauf: nichts tun; nahe am Ablauf: erneuern
	f = &fakeIdentity{}
	if _, _, ok := maintainIdentity(context.Background(), f, e, config{IdentityUntil: far}, idSec, yes); ok || f.renews != 0 {
		t.Fatal("weit vor Ablauf darf nicht erneuert werden")
	}
	if _, _, ok := maintainIdentity(context.Background(), f, e, config{IdentityUntil: near}, idSec, yes); !ok || f.renews != 1 {
		t.Fatal("nahe am Ablauf muss erneuert werden")
	}
	// Erneuern scheitert (zu früh/offline): bleibt
	f = &fakeIdentity{renErr: errOffline}
	if _, sec, ok := maintainIdentity(context.Background(), f, e, config{IdentityUntil: near}, idSec, yes); ok || sec != idSec {
		t.Fatal("bei Fehler muss der Schlüssel bleiben")
	}
}
