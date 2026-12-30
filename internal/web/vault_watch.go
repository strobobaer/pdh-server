package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Wächter des Kennwort-Tresors: meldet neue Versionen und Störungen an den Bereichsadministrator (vault.admin) und hält die
// Warnung der Statusleiste aktuell. Ist kein Tresor eingerichtet, fragt er weder den Agenten noch meldet er etwas.
// Läuft nur am aktiven Server (merkt sich in der Datenbank, was schon gemeldet ist).

const (
	vaultWatchFirst   = 2 * time.Minute
	vaultWatchEvery   = 10 * time.Minute
	vaultNagAfter     = 72 * time.Hour // so lange nach dem Erscheinen einer neuen Version wird täglich erinnert
	vaultNagEvery     = 24 * time.Hour
	vaultBackupMaxAge = 50 * time.Hour
	vaultMissingFor   = 24 * time.Hour // einmal melden; auf der Karte steht es weiter
	vaultJobMaxMin    = 75
)

// vaultNotified: was schon gemeldet ist (app_settings vault.notify).
type vaultNotified struct {
	Version   string    `json:"version,omitempty"`
	VersionAt time.Time `json:"version_at,omitzero"`
	Alarm     string    `json:"alarm,omitempty"`
	AlarmAt   time.Time `json:"alarm_at,omitzero"`
}

// vaultAlarm: Störung, die jemand sehen muss; "" = keine.
func vaultAlarm(st vaultStatus, now time.Time) string {
	s := st.State
	switch {
	case s.GateOpen:
		return "Die Verwaltungsseite des Tresors war von außen erreichbar. " + st.GateResult() + " Bitte in den Server-Einstellungen nachsehen."
	case st.Job.Running && st.JobMin >= vaultJobMaxMin:
		return "Ein Auftrag am Tresor läuft seit über einer Stunde und lässt sich nicht beenden. PDH-Updates warten so lange. Bitte auf der Karte nachsehen; hilft nichts, den Server neu starten."
	case st.Job.Running || st.Standby || st.ClusterUnknown:
		return ""
	case st.Wanted:
		return "Nach dem Serverwechsel ist der Tresor auf diesem Server noch nicht bereit. Das PDH holt es nach."
	case !st.Installed:
		return ""
	case st.off() && !st.Pending:
		return "" // abgeschaltet: so gewollt
	case st.Pending:
		return "Ein Vorgang am Tresor wurde unterbrochen und ist noch nicht zurückgesetzt."
	case !st.Running:
		return "Der Dienst des Tresors läuft nicht."
	case st.EnvStale:
		return "Nach dem Serverwechsel gelten im Tresor ältere Einstellungen. Bitte auf der Karte „Angaben übernehmen“ drücken."
	case s.Missing > 0 && now.Sub(s.MovedAt) < vaultMissingFor:
		return fmt.Sprintf("Nach dem Serverwechsel fehlt zu %d Anhängen im Tresor die Datei. Sie liegt vielleicht noch auf dem anderen Server im Papierkorb der Spiegelung (/var/lib/.pdh-papierkorb/JJJJ-MM-TT/tresor/attachments) oder in einer Sicherung.", s.Missing)
	case s.Live && s.GateErr != "":
		return "Die tägliche Sperrprüfung des Tresors ist nicht gelungen: " + s.GateErr
	case s.Note != "":
		return s.Note
	case s.BackupErr != "":
		return "Die Sicherung des Tresors ist fehlgeschlagen: " + s.BackupErr
	case s.Live && !s.BackupAt.IsZero() && now.Sub(s.BackupAt) > vaultBackupMaxAge:
		return "Der Tresor wurde seit mehr als zwei Tagen nicht gesichert."
	case st.PartnerProblem() != "" && st.Partner.Seen: // ist er weg, meldet das der Ausfallschutz
		return "Der andere Server könnte den Tresor gerade nicht übernehmen. " + st.PartnerProblem()
	// Zuletzt: Fehlversuche kann jeder von außen erzeugen, sie dürfen nichts anderes verdecken
	case st.FailsHour >= vaultCFFailAlarm: // ohne Zahl: Sonst käme bei jeder Änderung eine neue Meldung
		return "In der letzten Stunde sind am Tresor auffällig viele Anmeldungen gescheitert. Vielleicht probiert jemand Kennwörter durch. Ist der Zugang von außen eingeschaltet, schalte ihn im Zweifel aus."
	}
	return ""
}

// vaultMessages: was jetzt zu melden ist, und der neue Merker. Neue Version sofort, ab dem dritten Tag täglich; eine Störung
// sofort und danach täglich, bis sie behoben ist.
func vaultMessages(st vaultStatus, n vaultNotified, now time.Time) ([]string, vaultNotified) {
	var out []string
	if st.Installed && st.Newer && !st.off() {
		s := st.State
		nag := !s.NewSince.IsZero() && now.Sub(s.NewSince) >= vaultNagAfter && now.Sub(n.VersionAt) >= vaultNagEvery
		if n.Version != s.Latest || nag {
			t := "🔐 **Kennwort-Tresor:** Version " + s.Latest + " ist da, eingespielt ist " + st.Version + ". Neue Versionen schließen oft Sicherheitslücken. Bitte bald aktualisieren: Server-Einstellungen › Kennwort-Tresor."
			if st.Outside && !s.NewSince.IsZero() && now.Sub(s.NewSince) >= vaultCFOldAfter {
				t += " **Der Tresor ist auch von außen erreichbar.** Lässt sich das Update nicht bald einspielen, schalte „Zugang von außen“ so lange aus."
			}
			out = append(out, t)
			n.Version, n.VersionAt = s.Latest, now
		}
	}
	a := vaultAlarm(st, now)
	if a != "" && (a != n.Alarm || now.Sub(n.AlarmAt) >= vaultNagEvery) {
		out = append(out, "⚠️ **Kennwort-Tresor:** "+a)
		n.AlarmAt = now
	}
	if a == "" {
		n.AlarmAt = time.Time{}
	}
	n.Alarm = a
	return out, n
}

// StartVaultWatch: erster Lauf nach 2 min, dann alle 10 min.
func (h *Handler) StartVaultWatch(ctx context.Context) {
	go func() {
		t := time.NewTimer(vaultWatchFirst)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.vaultWatchOnce(ctx, time.Now())
				t.Reset(vaultWatchEvery)
			}
		}
	}()
}

func (h *Handler) vaultWatchOnce(ctx context.Context, now time.Time) {
	if h.db == nil || h.Mirror().On || !h.driveAgentConfigured() {
		return
	}
	rec := h.vaultRecordLoad(ctx)
	if !rec.Setup {
		h.vaultWarn.Store("")
		return
	}
	st, err := h.vaultStatusGet(ctx)
	if err != nil { // Agent startet gerade neu: nächster Lauf
		return
	}
	h.vaultReconcile(ctx, &rec, st)
	st.Outside = h.vaultOutsideOn(ctx)
	alarm := vaultAlarm(st, now)
	// Ein Neustart oder ein Rollentausch ist keine Störung: erst beim zweiten Mal melden
	if alarm != "" && !st.State.GateOpen && (!st.Running || strings.HasPrefix(alarm, "Der andere Server")) {
		if h.vaultDown.Add(1) < 2 {
			return
		}
	} else {
		h.vaultDown.Store(0)
	}
	h.vaultWarn.Store(alarm)
	var n vaultNotified
	raw := h.appSetting(ctx, vaultSetNotify, "")
	_ = json.Unmarshal([]byte(raw), &n)
	msgs, next := vaultMessages(st, n, now)
	b, _ := json.Marshal(next)
	if string(b) == raw {
		return
	}
	// erst merken, dann melden: scheitert das Merken, käme die Meldung sonst alle zehn Minuten
	if err := h.setAppSetting(ctx, vaultSetNotify, string(b)); err != nil {
		componentLog("tresor").Warn().Err(err).Msg("meldung merken")
		return
	}
	if len(msgs) == 0 {
		return
	}
	ids := h.usersWithPerm(ctx, permVaultAdmin, "")
	for _, m := range msgs {
		h.systemNotify(ctx, ids, m)
	}
}

// vaultWarnFor: Warnung für die Statusleiste, nur für Personen, die die Karte sehen dürfen.
func (h *Handler) vaultWarnFor(r *http.Request) string {
	w, _ := h.vaultWarn.Load().(string)
	if w == "" {
		w, _ = h.vaultCFWarn.Load().(string)
	}
	if w == "" {
		w, _ = h.vaultPeopleWarn.Load().(string)
	}
	if w == "" {
		return ""
	}
	u := h.cfdSessionUser(r)
	if u == nil {
		return ""
	}
	r = r.WithContext(context.WithValue(r.Context(), "user", u))
	if !coreOpen(r) || !h.vaultMaySee(r) {
		return ""
	}
	return "Kennwort-Tresor: " + w
}
