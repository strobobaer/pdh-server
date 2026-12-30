package main

// Kennwort-Tresor: Testmail und die regelmäßigen Läufe (täglich sichern und Sperre prüfen, alle
// sechs Stunden nach einer neuen Version fragen). Ist der Tresor nicht eingerichtet, passiert hier nichts.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"pdh/internal/core/vaultdist"
)

// vaultSendTest: Vaultwarden verschickt die Mail selbst – so ist genau der Weg geprüft, den später Einladungen nehmen.
func (a *updateAgent) vaultSendTest(ctx context.Context, token, to string) error {
	body, _ := json.Marshal(map[string]string{"email": to})
	code, b, err := a.vaultAdmin(ctx, token, http.MethodPost, "/admin/test/smtp", string(body))
	if errors.Is(err, errVaultNoAnswer) {
		return errors.New("Der Mail-Server antwortet nicht rechtzeitig (Name, Anschluss und Verschlüsselungsart prüfen)")
	}
	if err != nil {
		return err
	}
	if code == http.StatusOK {
		return nil
	}
	return errors.New(vaultMailReason(string(b)))
}

// vaultMailReason übersetzt die Fehlermeldung in feste Texte: Der Wortlaut des Mail-Servers könnte Zugangsdaten enthalten.
func vaultMailReason(s string) string {
	l := strings.ToLower(s)
	has := func(w ...string) bool {
		for _, x := range w {
			if strings.Contains(l, x) {
				return true
			}
		}
		return false
	}
	switch {
	case has("535", "534", "530", "authentication", "credentials"):
		return "Der Mail-Server lehnt Benutzer oder Kennwort ab"
	case has("certificate", "tls", "handshake"):
		return "Die verschlüsselte Verbindung zum Mail-Server kommt nicht zustande (Zertifikat oder Verschlüsselungsart prüfen)"
	case has("lookup", "dns", "resolve", "name or service"):
		return "Der Name des Mail-Servers ist nicht auffindbar"
	case has("timed out", "timeout", "refused", "unreachable", "connection error"):
		return "Der Mail-Server ist unter diesem Namen und Anschluss nicht erreichbar"
	case has("550", "553", "554", "sender", "relay"):
		return "Der Mail-Server lehnt Absender oder Empfänger ab"
	}
	return "Der Mail-Server hat die Testmail nicht angenommen. Einzelheiten stehen im Protokoll „Kennwort-Tresor“."
}

// vaultCheckLatest fragt nach der neuesten Version. Ein Fehler bleibt sichtbar, der letzte bekannte Stand gilt weiter.
func (a *updateAgent) vaultCheckLatest(ctx context.Context, now time.Time) error {
	v, err := a.vaultLatest(ctx)
	cur := a.vaultCurrent()
	cerr := a.vaultChange(func(st *vaultState) {
		st.LatestAt = now
		if err != nil {
			st.LatestErr = err.Error()
			return
		}
		st.LatestErr = ""
		if vaultdist.Compare(v, cur) <= 0 {
			st.NewSince = time.Time{}
		} else if v != st.Latest || st.NewSince.IsZero() {
			// Kommt vor dem Einspielen noch eine neuere, läuft die Frist weiter
			if st.NewSince.IsZero() {
				st.NewSince = now
			}
		}
		st.Latest = v
	})
	if err != nil {
		return err
	}
	return cerr
}

const (
	vaultLatestEvery = 6 * time.Hour
	vaultGateEvery   = 24 * time.Hour
	vaultRetryEvery  = time.Hour // nach einem Fehler
)

// vaultBackupDue: einmal am Tag, bevorzugt nachts zwischen 2 und 4 Uhr; spätestens nach 26 Stunden.
func vaultBackupDue(last, now time.Time) bool {
	age := now.Sub(last)
	return last.IsZero() || age >= 26*time.Hour || (age >= 20*time.Hour && now.Hour() >= 2 && now.Hour() < 4)
}

// vaultTick: ein Durchgang der Schleife. try merkt sich Versuche, damit ein Fehler nicht alle fünf Minuten wiederkommt.
func (a *updateAgent) vaultTick(ctx context.Context, now time.Time, try map[string]time.Time) {
	if !a.vaultInstalled() {
		return
	}
	// Ein halber Auftrag zuerst, und zwar so oft, bis es gelingt: Bis dahin steht der Tresor vielleicht
	if a.vaultPending() {
		if !a.vaultRecoverPending() || a.vaultPending() {
			return
		}
	}
	if a.vault.unsaved.Load() != nil { // der Datenträger war voll: nachholen
		_ = a.vaultChange(func(*vaultState) {})
	}
	st := a.vaultLoad()
	due := func(key string, want bool) bool { return want && now.Sub(try[key]) >= vaultRetryEvery }
	run := func(key string, rec vaultJobRec, f func(ctx context.Context, out io.Writer) error) {
		if a.vaultBegin() != nil {
			return // ein anderer Auftrag läuft; beim nächsten Durchgang wieder
		}
		try[key] = now
		if err := a.vaultRunJob(rec, f); err != nil {
			log.Printf("kennwort-tresor: %s: %v", rec.What, err)
		}
	}
	if due("version", now.Sub(st.LatestAt) >= vaultLatestEvery) {
		try["version"] = now
		if err := a.vaultCheckLatest(ctx, now); err != nil {
			log.Printf("kennwort-tresor: neueste Version nicht abfragbar: %v", err)
		}
	}
	switch {
	case st.Live && (a.vault.recheck.Load() || due("sperre", now.Sub(st.GateAt) >= vaultGateEvery || st.GateErr != "")):
		run("sperre", vaultJobRec{What: "Prüfung der Sperre", Kind: "gate"}, a.vaultGateCheck)
	case !st.Live && due("rest", st.Autostart || len(a.vaultOwnSites()) > 0):
		// Beim Schließen war nginx nicht umzustellen oder der Dienst nicht aus dem Start zu nehmen: nachholen, sobald es geht
		run("rest", vaultJobRec{What: "Abschalten abschließen", Kind: "recover"}, func(ctx context.Context, out io.Writer) error {
			if a.vaultLoad().Autostart {
				return a.vaultDisable(ctx, out)
			}
			return a.vaultRemoveSites(ctx)
		})
	}
	// Abgeschaltet ändert sich nichts mehr: Dann genügt die letzte Sicherung
	if due("sicherung", vaultBackupDue(st.BackupAt, now) && a.vaultActive(ctx)) {
		run("sicherung", vaultJobRec{What: "Tägliche Sicherung", Kind: "backup"}, func(ctx context.Context, out io.Writer) error { return a.vaultBackup(ctx, "taeglich", out) })
	}
}

// vaultPause bis zum nächsten Durchgang. Liegt ein halber Auftrag da, zuerst jede Minute (PostgreSQL startet vielleicht noch
// oder ein PDH-Update läuft), nach einer Viertelstunde im gewohnten Takt.
func (a *updateAgent) vaultPause(tries *int) time.Duration {
	if !a.vaultInstalled() || !a.vaultPending() {
		*tries = 0
	} else if *tries++; *tries <= 15 {
		return time.Minute
	}
	return 5 * time.Minute
}

func (a *updateAgent) vaultLoop(ctx context.Context) {
	if !a.drSupported() {
		return
	}
	for !a.vaultResume() { // die gemeinsame Sperre ist noch belegt, z. B. von einem PDH-Update
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
	try := map[string]time.Time{}
	tries := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(a.vaultPause(&tries)):
			a.vaultTick(ctx, time.Now(), try)
		}
	}
}
