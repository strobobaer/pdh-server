//go:build integration

package web

// SMTP: PDH_SMTP_INSECURE wird einmalig in die Einstellung übernommen; danach zählt nur noch die gespeicherte Wahl.

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/config"
	"pdh/pkg/database"
)

func TestSMTPInsecureAdoptOnce(t *testing.T) {
	dsn := os.Getenv("PDH_TEST_DSN")
	if dsn == "" {
		t.Skip("PDH_TEST_DSN nicht gesetzt")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := database.RunMigrations(ctx, pool, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	clean := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM app_settings WHERE key IN ($1, $2, $3)`, keySMTPInsecure, keySMTPHistory, keySMTPAdopted)
	}
	clean()
	defer clean()
	stored := func() string {
		var v string
		if err := pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, keySMTPInsecure).Scan(&v); err != nil {
			return ""
		}
		return v
	}
	mk := func(env bool) *Handler {
		h := &Handler{db: pool}
		h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "none", InsecureAuth: env, From: "a@b.de"})
		return h
	}

	// ohne Umgebungswert: nichts wird gespeichert, Prüfung an
	h := mk(false)
	if h.mailSendConfig().InsecureAuth || stored() != "" {
		t.Fatalf("ohne PDH_SMTP_INSECURE bleibt alles aus (gespeichert: %q)", stored())
	}

	// mit Umgebungswert: einmalige Übernahme samt Verlauf
	h = mk(true)
	if !h.mailSendConfig().InsecureAuth {
		t.Fatal("Altbetrieb: Prüfung bleibt zunächst aus")
	}
	if stored() != "on" {
		t.Fatalf("Übernahme fehlt: %q", stored())
	}
	card := h.smtpCard(ctx)
	if !card.Show || !card.Insecure || !card.Adopted || len(card.History) != 1 || !strings.Contains(card.History[0], "PDH_SMTP_INSECURE") {
		t.Fatalf("Karte: %+v", card)
	}

	// danach zählt nur die gespeicherte Einstellung: ohne Umgebungsvariable bleibt es aus
	h = mk(false)
	if !h.mailSendConfig().InsecureAuth {
		t.Fatal("gespeicherte Wahl gilt auch ohne PDH_SMTP_INSECURE")
	}

	// einschalten der Prüfung: gespeichert, gilt trotz gesetzter Umgebungsvariable
	h = mk(true)
	if err := h.smtpSet(ctx, "off", "TLS-Prüfung eingeschaltet", "tester"); err != nil {
		t.Fatal(err)
	}
	if h.mailSendConfig().InsecureAuth {
		t.Fatal("nach dem Einschalten der Prüfung zählt die Einstellung, nicht die Umgebung")
	}
	card = h.smtpCard(ctx)
	if card.Insecure || len(card.History) != 2 || !strings.Contains(card.History[0], "tester") {
		t.Fatalf("Karte nach Einschalten: %+v", card)
	}
	// ein zweiter Server mit gesetzter Umgebung übernimmt nichts mehr
	h2 := mk(true)
	if h2.mailSendConfig().InsecureAuth || stored() != "off" {
		t.Fatalf("keine zweite Übernahme (gespeichert: %q)", stored())
	}

	// Lesefehler: zuletzt bekannte Wahl bleibt (hier „Prüfung an“), auch mit gesetzter Umgebungsvariable
	pool2, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	h4 := &Handler{db: pool2}
	h4.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "none", InsecureAuth: true, From: "a@b.de"})
	if err := h4.smtpSet(ctx, "off", "TLS-Prüfung eingeschaltet", "tester"); err != nil {
		t.Fatal(err)
	}
	if h4.mailSendConfig().InsecureAuth {
		t.Fatal("gespeichert: Prüfung an")
	}
	pool2.Close() // ab jetzt scheitert jede Abfrage
	h4.smtpTLS.forget()
	if h4.mailSendConfig().InsecureAuth {
		t.Fatal("Lesefehler darf die Prüfung nicht abschalten (Umgebungsvariable ist gesetzt)")
	}

	// am Spiegel wird nichts geschrieben
	clean()
	h3 := mk(true)
	h3.mirror = MirrorInfo{On: true}
	if !h3.mailSendConfig().InsecureAuth || stored() != "" {
		t.Fatalf("Spiegel schreibt nicht (gespeichert: %q)", stored())
	}
}
