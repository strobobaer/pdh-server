package web

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"pdh/pkg/config"
)

// Ohne Datenbank gilt der Wert der Umgebung (bisheriges Verhalten).
func TestSMTPInsecureNoDB(t *testing.T) {
	h := &Handler{}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "none", InsecureAuth: true, From: "a@b.de"})
	if !h.mailSendConfig().InsecureAuth {
		t.Fatal("Umgebung gesetzt: Prüfung aus")
	}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "none", From: "a@b.de"})
	if h.mailSendConfig().InsecureAuth {
		t.Fatal("Umgebung nicht gesetzt: Prüfung an")
	}
}

// „Zertifikat vertrauen“: Vorgabe aus = Zertifikat wird geprüft; nur mit TLS wirksam.
func TestTrustCertMysqlMssql(t *testing.T) {
	base := map[string]string{"host": "sql01", "port": "3306", "use_tls": "true", "database": "d"}
	cfg, err := mysqlConfig(base)
	if err != nil || cfg.TLS == nil || cfg.TLS.InsecureSkipVerify {
		t.Fatalf("MySQL Vorgabe muss prüfen: %v %+v", err, cfg.TLS)
	}
	trust := map[string]string{"host": "sql01", "port": "3306", "use_tls": "true", "database": "d", "trust_cert": "true"}
	cfg, err = mysqlConfig(trust)
	if err != nil || cfg.TLS == nil || !cfg.TLS.InsecureSkipVerify {
		t.Fatalf("MySQL mit Haken: Zertifikat nicht prüfen, aber TLS: %v %+v", err, cfg.TLS)
	}
	noTLS := map[string]string{"host": "sql01", "use_tls": "false", "trust_cert": "true"}
	cfg, _ = mysqlConfig(noTLS)
	if cfg.TLS != nil {
		t.Fatal("ohne TLS bleibt es ohne TLS")
	}

	ms := map[string]string{"host": "sql01", "port": "1433", "use_tls": "true", "database": "d"}
	p, err := mssqlParse(ms, false)
	if err != nil || p.TLSConfig == nil || p.TLSConfig.InsecureSkipVerify {
		t.Fatalf("SQL Server Vorgabe muss prüfen: %v", err)
	}
	ms["trust_cert"] = "true"
	p, err = mssqlParse(ms, false)
	if err != nil || p.TLSConfig == nil || !p.TLSConfig.InsecureSkipVerify {
		t.Fatalf("SQL Server mit Haken: TLS ohne Prüfung: %v", err)
	}
	ms["use_tls"] = "false"
	if p, _ = mssqlParse(ms, false); p.TLSConfig != nil && p.TLSConfig.InsecureSkipVerify {
		t.Fatal("ohne TLS keine Wirkung")
	}
}

func TestSMTPCardRenders(t *testing.T) {
	for _, nf := range []bool{true, false} {
		for _, insecure := range []bool{true, false} {
			d := SecurityData{Cfg: *defaultSecConfig(), OwnOrigins: "'self'", Exempt: csrfExemptPaths}
			d.SMTP = SMTPCard{Show: true, Insecure: insecure, Adopted: insecure, History: []string{"19.12.2026 10:00 | System | übernommen aus PDH_SMTP_INSECURE"}}
			d.Title = "Security"
			d.Look = d.Brand.DefaultLook()
			d.NewFrame = nf
			out := renderFrameForTest(t, "security", d)
			if !strings.Contains(out, `id="smtp-tls"`) {
				t.Fatalf("Karte fehlt (insecure=%v)", insecure)
			}
			has := strings.Contains(out, "TLS-Prüfung einschalten")
			if has != insecure {
				t.Errorf("insecure=%v: Knopf „einschalten“ = %v", insecure, has)
			}
			if insecure && !strings.Contains(out, "TLS-Prüfung ist ausgeschaltet") {
				t.Error("klarer Hinweis fehlt")
			}
			if insecure && !strings.Contains(out, "übernommen aus PDH_SMTP_INSECURE") {
				t.Error("Herkunft fehlt")
			}
		}
	}
}

// Nie gelesen und die Datenbank antwortet nicht: geprüft (fail-closed), auch mit PDH_SMTP_INSECURE.
func TestSMTPInsecureNeverReadFailClosed(t *testing.T) {
	dead, err := pgxpool.New(context.Background(), "postgres://x:x@127.0.0.1:1/x?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer dead.Close()
	h := &Handler{db: dead}
	h.ConfigureMail(config.MailConfig{Transport: "smtp", Host: "mail.firma.de", User: "u", TLSMode: "none", InsecureAuth: true, From: "a@b.de"})
	if h.mailSendConfig().InsecureAuth {
		t.Fatal("bei Lesefehler ohne bekannten Wert muss die Prüfung gelten")
	}
	if !h.mailConfig().InsecureAuth { // mailConfig bleibt unverändert (Wert der Umgebung, keine Abfrage)
		t.Fatal("mailConfig liefert den Wert der Umgebung")
	}
}
