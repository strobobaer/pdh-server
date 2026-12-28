package web

// Lebenszeichen von domainctl (Paket 4, 0.82.473): Das PDH fragt jede Minute alle gemeldeten Geräte. Als
// Lebenszeichen zählt jede richtige Antwort eines Geräts und jede gültige Anfrage von domainctl. Bleibt es still,
// kommen eine Warnung und genau ein Ticket; nach fünf Tagen endet die Kopplung. Gezählt wird nur Zeit, in der das PDH
// selbst lief und gefragt hat. Nur am aktiven Server (main.go).

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"

	recorigin "pdh/internal/core/origin"
	"pdh/internal/modules/tickets"
)

const (
	keyDirectoryWarnMin   = "directory.warn_minutes"
	keyDirectoryTicketMin = "directory.ticket_minutes"

	directorySilentDefault = 24 * 60 // Minuten
	directorySilentMin     = 5
	directorySilentMax     = 4 * 24 * 60
	directoryEndAfter      = 5 * 24 * time.Hour // fest
	directoryWatchEvery    = time.Minute
	directoryWatchMaxStep  = 90 * time.Second // mehr zählt ein Lauf nie (angehaltener Rechner, hängender Lauf)
	directoryTicketTag     = "domainctl-ausfall"
)

// Antworten eines Geräts.
const (
	dirOK        = "ok"
	dirGone      = "weg"
	dirOtherCert = "zertifikat"
	dirDenied    = "schluessel"
	dirUncoupled = "ungekoppelt"
	dirUnknown   = "unbekannt"
	dirOdd       = "unerwartet"
)

var dirStateText = map[string]string{
	"":           "noch nicht gefragt",
	dirOK:        "antwortet",
	dirGone:      "nicht erreichbar",
	dirOtherCert: "anderes Zertifikat",
	dirDenied:    "lehnt den Schlüssel ab",
	dirUncoupled: "meldet: nicht gekoppelt",
	dirUnknown:   "kennt seinen Zustand nicht",
	dirOdd:       "unerwartete Antwort",
}

type dirProbeResult struct {
	State        string
	Main, Domain bool
}

// directoryOutbound: Die Adressen meldet die Gegenstelle – deshalb nur eigenes Netz, nie dieser Rechner, link-local
// oder Metadaten (outbound_guard.go). Variable nur für Tests.
var directoryOutbound = outboundPolicy{AllowPrivate: true}

// directoryProbe fragt ein Gerät. Der Schlüssel geht erst hinaus, wenn das Zertifikat das gemeldete ist.
func directoryProbe(ctx context.Context, d dirDevice, key string) dirProbeResult {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var other atomic.Bool
	client := newOutboundClient(directoryOutbound, 8*time.Second, 0, true)
	tr := client.Transport.(*http.Transport)
	tr.Proxy, tr.DisableKeepAlives = nil, true // Geräte im eigenen Netz, nie über einen Proxy
	tr.TLSClientConfig = &tls.Config{
		InsecureSkipVerify: true, MinVersion: tls.VersionTLS12, //nolint:gosec // statt der Kette zählt der gemeldete Fingerabdruck
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 || subtle.ConstantTimeCompare([]byte(sha256Hex(cs.PeerCertificates[0].Raw)), []byte(d.Abdruck)) != 1 {
				other.Store(true)
				return errors.New("anderes Zertifikat")
			}
			return nil
		},
	}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.Adresse, nil)
	if err != nil {
		return dirProbeResult{State: dirGone}
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		if other.Load() {
			return dirProbeResult{State: dirOtherCert}
		}
		return dirProbeResult{State: dirGone}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		var a struct {
			Geraet      string `json:"geraet"`
			Hauptgeraet bool   `json:"hauptgeraet"`
			Domaene     bool   `json:"domaene"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&a) != nil || a.Geraet == "" {
			return dirProbeResult{State: dirOdd}
		}
		return dirProbeResult{State: dirOK, Main: a.Hauptgeraet, Domain: a.Domaene}
	case http.StatusUnauthorized:
		return dirProbeResult{State: dirDenied}
	case http.StatusNotFound:
		return dirProbeResult{State: dirUncoupled}
	case http.StatusServiceUnavailable:
		return dirProbeResult{State: dirUnknown}
	}
	return dirProbeResult{State: dirOdd}
}

// directoryProbeAll fragt alle Geräte gleichzeitig.
func (h *Handler) directoryProbeAll(ctx context.Context, devs []dirDeviceRow, key string) []dirProbeResult {
	probe := h.dir.probeFn
	if probe == nil {
		probe = directoryProbe
	}
	out := make([]dirProbeResult, len(devs))
	var wg sync.WaitGroup
	for i := range devs {
		wg.Go(func() { out[i] = probe(ctx, devs[i].dirDevice, key) })
	}
	wg.Wait()
	return out
}

// directoryTimesOK: Warnung und Ticket zwischen 5 Minuten und 4 Tagen, das Ticket nie vor der Warnung.
func directoryTimesOK(warn, ticket int) error {
	if warn < directorySilentMin || ticket < directorySilentMin || warn > directorySilentMax || ticket > directorySilentMax {
		return errors.New("Erlaubt sind 5 Minuten bis 4 Tage (96 Stunden).")
	}
	if ticket < warn {
		return errors.New("Das Ticket darf nicht vor der Warnung kommen.")
	}
	return nil
}

// directoryTimes: die eingestellten Minuten; Unlesbares oder Unerlaubtes fällt auf die Vorgabe zurück.
func (h *Handler) directoryTimes(ctx context.Context) (warn, ticket int) {
	get := func(key string) int {
		n, err := strconv.Atoi(h.getUpdateSetting(ctx, key, ""))
		if err != nil {
			return directorySilentDefault
		}
		return n
	}
	warn, ticket = get(keyDirectoryWarnMin), get(keyDirectoryTicketMin)
	if directoryTimesOK(warn, ticket) != nil {
		return directorySilentDefault, directorySilentDefault
	}
	return warn, ticket
}

// directorySpan: „2 Tage 3 Stunden“, „45 Minuten“.
func directorySpan(d time.Duration) string { return directorySpanIn(defaultLang, d) }

func directorySpanIn(lang string, d time.Duration) string {
	m := int(d.Minutes())
	unit := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + tr(lang, one)
		}
		return strconv.Itoa(n) + " " + tr(lang, many)
	}
	switch days, hours := m/1440, m%1440/60; {
	case days > 0 && hours > 0:
		return unit(days, "Tag", "Tage") + " " + unit(hours, "Stunde", "Stunden")
	case days > 0:
		return unit(days, "Tag", "Tage")
	case hours > 0 && m%60 > 0:
		return unit(hours, "Stunde", "Stunden") + " " + unit(m%60, "Minute", "Minuten")
	case hours > 0:
		return unit(hours, "Stunde", "Stunden")
	}
	return unit(m, "Minute", "Minuten")
}

// directoryMainMissing: Ein Gerät antwortet, aber keines davon ist das Hauptgerät. Wird angezeigt, zählt nicht als Stille.
func directoryMainMissing(devs []dirDeviceRow) bool {
	any := false
	for _, d := range devs {
		if d.State == dirOK {
			if d.Main {
				return false
			}
			any = true
		}
	}
	return any
}

// directoryMissing beschreibt für Warnung und Ticket, wer fehlt.
func directoryMissing(devs []dirDeviceRow) string {
	if len(devs) == 0 {
		return "domainctl hat keine Geräte gemeldet und fragt das PDH nicht mehr."
	}
	var lines []string
	main := false
	for _, d := range devs {
		role := "Gerät"
		if d.Main {
			role, main = "Hauptgerät", true
		}
		lines = append(lines, fmt.Sprintf("- %s %s: %s", role, d.Name, dirStateText[d.State]))
	}
	head := "Es fehlen alle Geräte, auch das Hauptgerät."
	switch {
	case len(devs) == 1:
		head = "Das einzige Gerät fehlt."
	case len(devs) == 2:
		head = "Es fehlen beide Geräte, also auch das Hauptgerät."
	case !main:
		head = "Es fehlen alle Geräte."
	}
	return head + "\n" + strings.Join(lines, "\n")
}

// StartDirectoryWatch: Prüflauf jede Minute. Nicht gekoppelt oder ausgeschaltet geschieht nichts.
func (h *Handler) StartDirectoryWatch(ctx context.Context) {
	go func() {
		t := time.NewTicker(directoryWatchEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				func() {
					defer func() {
						if rec := recover(); rec != nil {
							componentLog("domainctl").Error().Interface("panic", rec).Msg("prüflauf abgestürzt")
						}
					}()
					if err := h.directoryWatchOnce(ctx, now); err != nil {
						componentLog("domainctl").Error().Err(err).Msg("prüflauf")
					}
				}()
			}
		}
	}()
}

// directoryWatchOnce: ein Durchlauf. Übersprungene Läufe zählen keine Stille.
func (h *Handler) directoryWatchOnce(ctx context.Context, now time.Time) error {
	h.dir.watchMu.Lock()
	defer h.dir.watchMu.Unlock()
	last := h.dir.lastTick
	h.dir.lastTick = time.Time{}
	if h.db == nil || !h.directoryWritable() || !h.directoryOn(ctx) {
		return nil
	}
	st, err := h.directoryCoupling(ctx, h.db)
	if err != nil || !st.Coupled() {
		return err
	}
	devs, err := h.directoryDeviceRows(ctx, h.db)
	if err != nil {
		return err
	}
	step := time.Duration(0)
	if !last.IsZero() {
		step = min(max(now.Sub(last), 0), directoryWatchMaxStep)
	}
	alive := h.dir.alive.Swap(false)
	if len(devs) > 0 {
		key, err := decryptSecret(h.directoryPeerKey(), st.PeerEnc)
		if err != nil || key == "" {
			// Ohne Schlüssel kann das PDH nicht fragen: Das liegt am PDH und zählt nicht als Stille.
			componentLog("domainctl").Error().Err(err).Msg("schlüssel für die geräte nicht lesbar")
			step = 0
		} else {
			probes := h.directoryProbeAll(ctx, devs, key)
			moved := slices.ContainsFunc(probes, func(p dirProbeResult) bool { return p.State == dirOK && p.Main })
			for i, p := range probes {
				d := &devs[i]
				d.State = p.State
				if p.State == dirOK {
					alive = true
					d.Main, d.Domain = p.Main, p.Domain
				} else if moved {
					d.Main = false // ein anderes Gerät ist jetzt das Hauptgerät
				}
			}
		}
	}
	var after []func()
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		cur, err := lockDirectoryCoupling(ctx, tx)
		if err != nil {
			return err
		}
		if !cur.Coupled() || !cur.CoupledAt.Equal(*st.CoupledAt) {
			return nil // inzwischen gelöst oder neu gekoppelt
		}
		for _, d := range devs {
			if _, err := tx.Exec(ctx, `UPDATE directory_devices SET state = $2, is_main = $3, domain_ok = $4, checked_at = $5,
				last_ok = CASE WHEN $2 = 'ok' THEN $5 ELSE last_ok END WHERE name = $1 AND fingerprint = $6 AND address = $7`,
				d.Name, d.State, d.Main, d.Domain, now, d.Abdruck, d.Adresse); err != nil {
				return err
			}
		}
		// Die Abfragen dauern bis zu 8 s: Kam währenddessen eine gültige Anfrage, ist domainctl da.
		if h.dir.alive.Swap(false) {
			alive = true
		}
		if alive {
			after, err = h.directoryBack(ctx, tx, cur, now)
			return err
		}
		cur.Silent = (cur.Silent + step).Round(time.Second) // gespeichert werden ganze Sekunden; abgeschnitten fehlte je Lauf fast eine
		after, err = h.directorySilence(ctx, tx, cur, devs, now)
		return err
	})
	if err != nil {
		if alive {
			h.dir.alive.Store(true) // das Lebenszeichen gilt beim nächsten Lauf
		}
		return err
	}
	h.dir.lastTick = now
	for _, f := range after {
		f()
	}
	return nil
}

func dirTime(t *time.Time) string {
	if t == nil {
		return "–"
	}
	return alarmTime(*t)
}

// directoryBack: ein Lebenszeichen. Nach einer Warnung stehen Uhrzeit und Dauer am Ticket; geschlossen wird es von Hand.
func (h *Handler) directoryBack(ctx context.Context, tx pgx.Tx, st directoryCoupling, now time.Time) ([]func(), error) {
	var after []func()
	if st.WarnedAt != nil || st.TicketAt != nil {
		text := fmt.Sprintf("domainctl ist seit %s wieder da. Letztes Lebenszeichen davor: %s, Dauer der Stille: %s.",
			alarmTime(now), dirTime(st.LastAlive), directorySpan(st.Silent))
		// in einem Sicherungspunkt: ein Fehler am Ticket hält das Ende des Ausfalls nicht auf
		if err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error { return h.directoryTicketNote(ctx, sp, st.TicketID, text) }); err != nil {
			componentLog("domainctl").Error().Err(err).Msg("vermerk am ticket")
		}
		after = append(after, func() { h.directoryNotify("✅ " + text) })
	}
	_, err := tx.Exec(ctx, `UPDATE directory_coupling SET last_alive = $1, silent_seconds = 0, warned_at = NULL, ticket_at = NULL, ticket_id = NULL`, now)
	return after, err
}

// directorySilence: kein Lebenszeichen. Warnung, genau ein Ticket je Ausfall, nach fünf Tagen das Ende.
func (h *Handler) directorySilence(ctx context.Context, tx pgx.Tx, st directoryCoupling, devs []dirDeviceRow, now time.Time) ([]func(), error) {
	warn, ticket := h.directoryTimes(ctx)
	if _, err := tx.Exec(ctx, `UPDATE directory_coupling SET silent_seconds = $1`, int64(st.Silent/time.Second)); err != nil {
		return nil, err
	}
	var after []func()
	msg := ""
	if st.WarnedAt == nil && st.Silent >= time.Duration(warn)*time.Minute {
		if _, err := tx.Exec(ctx, `UPDATE directory_coupling SET warned_at = $1`, now); err != nil {
			return nil, err
		}
		msg = fmt.Sprintf("⚠️ Kein Lebenszeichen von domainctl seit %s (letztes: %s).\n%s\n/admin/domainctl",
			directorySpan(st.Silent), dirTime(st.LastAlive), directoryMissing(devs))
	}
	if st.TicketAt == nil && st.Silent >= time.Duration(max(ticket, warn))*time.Minute {
		var tk *directoryTicketMade
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) (err error) { // ein Fehler hier hält die Zählung und das Ende nicht auf
			tk, err = h.directoryTicket(ctx, sp, st, devs, now)
			return err
		})
		if err != nil {
			componentLog("domainctl").Error().Err(err).Msg("ticket anlegen – nächster Lauf versucht es wieder")
		} else {
			st.TicketID = tk.id
			if tk.after != nil {
				after = append(after, tk.after)
			}
			if msg == "" {
				msg = "🎫 domainctl fehlt weiter: Ticket für die IT."
			}
			msg += "\nTicket: /tickets/" + tk.id
		}
	}
	if st.Silent >= directoryEndAfter {
		text := fmt.Sprintf("Seit 5 Tagen kein Lebenszeichen von domainctl: Die Kopplung wurde am %s beendet. Benutzer und Verknüpfungen sind unverändert. Zum Weiterarbeiten neu koppeln.", alarmTime(now))
		if err := h.directoryUncoupleTx(ctx, tx, st, false, text); err != nil {
			return nil, err
		}
		componentLog("domainctl").Warn().Msg("kopplung nach 5 tagen ohne lebenszeichen beendet")
		msg = "⛔ " + text + "\n/admin/domainctl"
	}
	if msg != "" {
		after = append(after, func() { h.directoryNotify(msg) })
	}
	return after, nil
}

type directoryTicketMade struct {
	id    string
	after func()
}

// directoryTicket legt das Ticket an die IT an. Ist noch eines aus einem früheren Ausfall offen, kommt der neue
// Ausfall dort als Kommentar dazu.
func (h *Handler) directoryTicket(ctx context.Context, tx pgx.Tx, st directoryCoupling, devs []dirDeviceRow, now time.Time) (*directoryTicketMade, error) {
	if h.tickets == nil {
		return nil, errors.New("tickets sind an diesem Server nicht verfügbar")
	}
	text := fmt.Sprintf("domainctl gibt seit %s kein Lebenszeichen mehr (letztes: %s).\n\n%s", directorySpan(st.Silent), dirTime(st.LastAlive), directoryMissing(devs))
	made := &directoryTicketMade{}
	err := tx.QueryRow(ctx, `SELECT id::text FROM tickets WHERE tags @> jsonb_build_array($1::text)
		AND status IN ('open', 'in_progress', 'pending') AND archived_at IS NULL ORDER BY created_at DESC LIMIT 1`, directoryTicketTag).Scan(&made.id)
	switch {
	case err == nil:
		if err := h.directoryTicketNote(ctx, tx, made.id, "Erneut: "+text); err != nil {
			return nil, err
		}
	case errors.Is(err, pgx.ErrNoRows):
		_, user, group, err := h.itNetRecipients(ctx)
		if err != nil {
			return nil, err
		}
		tk, err := h.tickets.CreateInTx(ctx, tx, &tickets.CreateInput{
			Title: "domainctl antwortet nicht",
			Description: text + "\n\nBitte prüfen: Laufen die Geräte, ist das Netz in Ordnung? Kommt domainctl wieder, trägt das PDH Uhrzeit und Dauer hier ein. " +
				"Nach 5 Tagen ohne Lebenszeichen endet die Kopplung von selbst; Benutzer und Verknüpfungen bleiben.\n/admin/domainctl",
			Priority: h.itNetPriority(ctx), AssignedTo: user, ResponsibleTo: user, AssignedGroupID: group,
			Tags: []string{directoryTicketTag}, Origin: recorigin.Alarm, OriginLabel: "domainctl"}, pdhSystemUserID)
		if err != nil {
			return nil, err
		}
		// der allgemeine Anlege-Hinweis entfällt, die Nachricht kommt von hier (wie bei den Netz-Alarmen)
		if _, err := tx.Exec(ctx, `DELETE FROM record_change_queue WHERE module = 'ticket' AND record_id = $1::uuid AND kind = 'created'`, tk.ID); err != nil {
			return nil, err
		}
		made.id, made.after = tk.ID, func() { h.tickets.AfterCreate(tk) }
	default:
		return nil, err
	}
	_, err = tx.Exec(ctx, `UPDATE directory_coupling SET ticket_at = $1, ticket_id = $2::uuid`, now, made.id)
	return made, err
}

// directoryTicketNote: Kommentar am Ticket des Ausfalls ("" oder gelöscht: nichts).
func (h *Handler) directoryTicketNote(ctx context.Context, tx pgx.Tx, id, text string) error {
	if id == "" || h.tickets == nil || text == "" {
		return nil
	}
	return itNetAlarmSink{h: h}.comment(ctx, tx, id, text)
}

// directoryNotify: Hinweis an die IT (Empfänger wie bei den Netz-Alarmen), sonst an die Administratoren.
func (h *Handler) directoryNotify(text string) {
	if h.dir.noteFn != nil {
		h.dir.noteFn(text)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ids, _, _, err := h.itNetRecipients(ctx)
	if err != nil || len(ids) == 0 {
		ids = h.adminIDs(ctx)
	}
	h.systemNotify(ctx, ids, text)
}
