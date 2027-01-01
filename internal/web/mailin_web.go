package web

// E-Mail-Eingang, Oberfläche (Pakete E0/E1): Prüfliste unter /mailin, Einrichtung unter /mailin/settings.
// Zugriff: Prüfliste mit dem Recht mailin.review, Einrichtung mit mailin.admin – beide gelten nur „überall“, weil die Mails
// keiner Abteilung gehören. Entscheidungen laufen in einer Transaktion mit Sperre der Zeile, damit zwei Personen nicht
// dieselbe Mail doppelt anlegen. Anhänge werden nur ausgeliefert, wenn die Virenprüfung sie freigegeben hat.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/mailin"
	"pdh/internal/core/recmove"
	"pdh/internal/core/vorgnr"
	"pdh/internal/modules/attachments"
)

var mailinIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// mailinRow: eine Mail der Prüfliste bzw. des Nachweises.
type mailinRow struct {
	ID, Mailbox, From, FromName, Subject, Body string
	ReceivedText, Status, StatusText           string
	Reason, ReasonText, AuthText               string
	Kind, KindText, RefType, RefID, RefCode    string
	RefLink                                    string
	RefNr                                      string // Vorgangsnummer („TK-0012“); leer ohne Sicht auf den Vorgang (mailinNumbers)
	AuthPass                                   bool
	Atts                                       []mailinAttRow
	// Paket E2: Antwort auf einen Vorgang (Ziel nur beim Ansehen einer Mail aus der Prüfliste ermittelt)
	ReplyCode, ReplyLink, ReplyKindText string
	IsComment                           bool // als Kommentar angehängt
}

// mailinBlockedRow: ein Eintrag der Sperrliste.
type mailinBlockedRow struct {
	Key, Shown, Reason, By, When string
	Domain                       bool
}

type mailinAttRow struct {
	ID, Name, StatusText string
	SizeText             string
	Clean                bool
}

// MailinData: Daten der Seite /mailin.
type MailinData struct {
	BaseData
	Message, Error string
	Review, Done   []mailinRow
	Detail         *mailinRow
	CanAdmin       bool
	NoMailbox      bool
	LastError      string
	Blocked        []mailinBlockedRow
}

// MailinSettingsData: Daten der Seite /mailin/settings.
type MailinSettingsData struct {
	BaseData
	Message, Error string
	Boxes          []mailinMailbox
	Form           *mailinMailbox
	Infra          []mailinInfra
	Configured     bool
	LastOKText     map[string]string
	Blocked        []mailinBlockedRow
	Keep           mailinKeep
	PurgeLast      string
}

type mailinInfra struct{ ID, Name string }

func mailinReasonText(lang, reason string) string {
	switch reason {
	case mailin.ReasonUnknown:
		return tr(lang, "Absender ist kein bekannter Benutzer")
	case mailin.ReasonAuthFail:
		return tr(lang, "Absenderprüfung nicht bestanden")
	case mailin.ReasonVirus:
		return tr(lang, "Anhang auffällig")
	case mailin.ReasonReply:
		return tr(lang, "Antwort auf einen bestehenden Vorgang")
	case mailin.ReasonComment:
		return tr(lang, "als Kommentar angehängt")
	case mailin.ReasonReplyUnknown:
		return tr(lang, "Antwort: Bezugscode gehört zu keinem Vorgang")
	case mailin.ReasonReplyForeign:
		return tr(lang, "Antwort von einem anderen Absender als dem der Bestätigung")
	case mailin.ReasonReplyClosed:
		return tr(lang, "Antwort auf einen abgeschlossenen Vorgang")
	case mailin.ReasonExpired:
		return tr(lang, "Frist der Prüfliste abgelaufen")
	case mailin.ReasonNoSubject:
		return tr(lang, "Mail ohne Inhalt")
	case mailin.ReasonAuto:
		return tr(lang, "automatische Antwort")
	case mailin.ReasonOwn:
		return tr(lang, "eigene Adresse")
	case mailin.ReasonBlocked:
		return tr(lang, "Absender gesperrt")
	case mailin.ReasonRate:
		return tr(lang, "zu viele Mails vom Absender")
	case reasonError:
		return tr(lang, "Verarbeitung fehlgeschlagen")
	}
	return ""
}

func mailinAttStatusText(lang, st string) string {
	switch st {
	case "clean":
		return tr(lang, "geprüft")
	case "unscanned":
		return tr(lang, "nicht geprüft (gesperrt)")
	case "infected":
		return tr(lang, "Virus gefunden")
	case "blocked_type":
		return tr(lang, "Dateiart nicht erlaubt")
	case "too_large":
		return tr(lang, "zu groß")
	}
	return tr(lang, "Fehler")
}

func mailinSizeText(n int64) string {
	switch {
	case n >= 1<<20:
		return commaNum(float64(n)/(1<<20)) + " MB"
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}

func (h *Handler) mailinMayReview(r *http.Request) bool {
	return h.hasPermEverywhere(r, permMailinReview)
}

func (h *Handler) mailinMayAdmin(r *http.Request) bool {
	return h.hasPermEverywhere(r, permMailinAdmin)
}

func (h *Handler) mailinRows(ctx context.Context, lang, where string, limit int, args ...any) ([]mailinRow, error) {
	rows, err := h.db.Query(ctx, `SELECT m.id::text, b.name, m.from_addr, m.from_name, m.subject, m.body, m.received_at, m.status, m.reason,
			m.auth_pass, m.auth_detail, m.kind, m.ref_type, COALESCE(m.ref_id::text, ''), COALESCE(m.ref_code, ''), m.reply_code,
			COALESCE((SELECT d.infrastructure_id::text FROM downtimes d WHERE m.ref_type = 'downtime' AND d.id = m.ref_id), '')
		FROM mailin_messages m JOIN mailin_mailboxes b ON b.id = m.mailbox_id WHERE `+where+`
		ORDER BY m.received_at DESC LIMIT `+fmt.Sprint(limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mailinRow
	for rows.Next() {
		var m mailinRow
		var rec time.Time
		var infra string
		if err := rows.Scan(&m.ID, &m.Mailbox, &m.From, &m.FromName, &m.Subject, &m.Body, &rec, &m.Status, &m.Reason, &m.AuthPass,
			&m.AuthText, &m.Kind, &m.RefType, &m.RefID, &m.RefCode, &m.ReplyCode, &infra); err != nil {
			return nil, err
		}
		m.ReceivedText = rec.In(workLocation).Format("02.01.2006 15:04")
		m.ReasonText = mailinReasonText(lang, m.Reason)
		m.IsComment = m.Status == mailinStatusOK && m.Reason == mailin.ReasonComment
		switch m.Status {
		case mailinStatusOK:
			m.StatusText = tr(lang, "angelegt")
		case mailinStatusOut:
			m.StatusText = tr(lang, "verworfen")
		default:
			m.StatusText = tr(lang, "zu prüfen")
		}
		m.KindText = tr(lang, "Ticket")
		if m.Kind == "fault" {
			m.KindText = tr(lang, "Störung")
		}
		switch m.RefType {
		case "ticket":
			m.KindText = tr(lang, "Ticket")
		case "fault":
			m.KindText = tr(lang, "Störung")
		case "setup": // umgewandelt, ebenso Stillstand
			m.KindText = tr(lang, "Rüstzeit")
		case "downtime":
			m.KindText = tr(lang, "Stillstand")
		}
		if m.RefID != "" {
			m.RefLink = recmove.DetailURL(m.RefType, m.RefID, infra)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// mailinNumbers setzt die Vorgangsnummern – nur bei Vorgängen, die die Person sehen darf. Das Recht für die Prüfliste
// genügt dafür nicht (Ansichtsrecht, Abteilung, Anlagen im Bau). Ohne Nummer bleibt die Zeile wie bisher.
func (h *Handler) mailinNumbers(r *http.Request, lists ...[]mailinRow) {
	scope := h.requestScope(r)
	for _, art := range []vorgnr.Art{vorgnr.Ticket, vorgnr.Stoerung} {
		kind := string(art)
		var ids []string
		for _, l := range lists {
			for _, m := range l {
				if m.RefType == kind && m.RefID != "" {
					ids = append(ids, m.RefID)
				}
			}
		}
		if len(ids) == 0 {
			continue
		}
		cond, args := sightSQL(scope, kind, "r", 1)
		rows, err := h.db.Query(r.Context(), `SELECT r.id::text, `+vorgnr.SQL(art, "r")+` FROM `+vorgnr.Tabelle[art]+` r
			WHERE r.id = ANY($1::uuid[])`+cond, append([]any{ids}, args...)...)
		if err != nil {
			componentLog("mailin").Warn().Err(err).Msg("prüfliste: vorgangsnummern")
			continue
		}
		nrs := map[string]string{}
		for rows.Next() {
			var id, nr string
			if rows.Scan(&id, &nr) == nil {
				nrs[id] = nr
			}
		}
		rows.Close()
		for id := range nrs {
			if !h.canViewRec(r, kind, id) {
				delete(nrs, id)
			}
		}
		for _, l := range lists {
			for i := range l {
				if l[i].RefType == kind {
					l[i].RefNr = nrs[l[i].RefID]
				}
			}
		}
	}
}

func (h *Handler) mailinAtts(ctx context.Context, lang, msgID string) ([]mailinAttRow, error) {
	rows, err := h.db.Query(ctx, `SELECT id::text, filename, size_bytes, status FROM mailin_attachments WHERE message_id = $1::uuid ORDER BY created_at, id`, msgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mailinAttRow
	for rows.Next() {
		var a mailinAttRow
		var size int64
		var st string
		if err := rows.Scan(&a.ID, &a.Name, &size, &st); err != nil {
			return nil, err
		}
		a.SizeText, a.Clean, a.StatusText = mailinSizeText(size), st == "clean", mailinAttStatusText(lang, st)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (h *Handler) renderMailin(w http.ResponseWriter, r *http.Request, status int, errText string) {
	lang := h.requestLang(r)
	d := MailinData{BaseData: h.baseData(r, "mailin", "E-Mail-Eingang", "Vorgänge"), Error: errText, CanAdmin: h.mailinMayAdmin(r)}
	d.BaseData.MailinAdmin = d.CanAdmin
	switch r.URL.Query().Get("ok") {
	case "ticket":
		d.Message = tr(lang, "Ticket angelegt.")
	case "fault":
		d.Message = tr(lang, "Störung angelegt.")
	case "discard":
		d.Message = tr(lang, "Mail verworfen.")
	case "block":
		d.Message = tr(lang, "Mail verworfen und Absender gesperrt.")
	case "blockdomain":
		d.Message = tr(lang, "Mail verworfen und die Domain des Absenders gesperrt.")
	case "comment":
		d.Message = tr(lang, "Mail als Kommentar angehängt.")
	}
	ctx := r.Context()
	var err error
	if d.Review, err = h.mailinRows(ctx, lang, `m.status = 'review'`, 200); err == nil {
		d.Done, err = h.mailinRows(ctx, lang, `m.status <> 'review'`, 50)
		h.mailinNumbers(r, d.Review, d.Done)
	}
	if err == nil {
		if id := r.URL.Query().Get("id"); mailinIDRe.MatchString(id) {
			var one []mailinRow
			if one, err = h.mailinRows(ctx, lang, `m.id = $1::uuid`, 1, id); err == nil && len(one) == 1 {
				h.mailinNumbers(r, one)
				d.Detail = &one[0]
				d.Detail.Atts, err = h.mailinAtts(ctx, lang, id)
				if err == nil && d.Detail.Status == mailinStatusRev && d.Detail.ReplyCode != "" {
					err = h.mailinFillReplyTarget(ctx, lang, d.Detail)
				}
			}
		}
	}
	if err == nil {
		d.Blocked, err = h.mailinBlockedList(ctx)
	}
	if err == nil {
		var n int
		err = h.db.QueryRow(ctx, `SELECT count(*), COALESCE(max(last_error) FILTER (WHERE last_error <> ''), '') FROM mailin_mailboxes`).Scan(&n, &d.LastError)
		d.NoMailbox = n == 0
	}
	if err != nil {
		componentLog("mailin").Error().Err(err).Msg("prüfliste lesen")
		d.Error = tr(lang, "Die Prüfliste konnte nicht gelesen werden. Bitte später erneut versuchen.")
	}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "mailin", d)
}

// MailinPage: GET /mailin
func (h *Handler) MailinPage(w http.ResponseWriter, r *http.Request) {
	if !h.mailinMayReview(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Prüfliste“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	h.renderMailin(w, r, http.StatusOK, "")
}

// MailinAttachment: GET /mailin/{id}/attachment/{aid} – nur geprüfte Anhänge, immer als Download.
func (h *Handler) MailinAttachment(w http.ResponseWriter, r *http.Request) {
	if !h.mailinMayReview(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Prüfliste“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	id, aid := chi.URLParam(r, "id"), chi.URLParam(r, "aid")
	if !mailinIDRe.MatchString(id) || !mailinIDRe.MatchString(aid) {
		http.NotFound(w, r)
		return
	}
	var name, mime, path string
	err := h.db.QueryRow(r.Context(), `SELECT filename, mimetype, filepath FROM mailin_attachments
		WHERE id = $1::uuid AND message_id = $2::uuid AND status = 'clean' AND filepath <> ''`, aid, id).Scan(&name, &mime, &path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(attachments.UploadDir, filepath.FromSlash(path))
	if !strings.HasPrefix(filepath.ToSlash(path), mailinDir+"/") || strings.Contains(path, "..") {
		http.NotFound(w, r)
		return
	}
	data, err := os.ReadFile(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+mailin.SafeFilename(name)+"\"")
	_, _ = w.Write(data)
}

// MailinDecide: POST /mailin/{id}/ticket|fault|discard|block
func (h *Handler) MailinDecide(act string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		if !h.mailinMayReview(r) {
			http.Error(w, tr(lang, "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Prüfliste“ in allen Abteilungen."), http.StatusForbidden)
			return
		}
		id := chi.URLParam(r, "id")
		if !mailinIDRe.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		uid := getUser(r).ID
		if uid == "" {
			http.Error(w, tr(lang, "Bitte anmelden."), http.StatusUnauthorized)
			return
		}
		after, err := h.mailinDecide(r.Context(), id, act, uid)
		if err != nil {
			h.renderMailin(w, r, http.StatusConflict, tr(lang, plainErr(err)))
			return
		}
		if after != nil {
			after()
		}
		http.Redirect(w, r, "/mailin?ok="+act, http.StatusSeeOther)
	}
}

// mailinDecide führt die Entscheidung einer Person aus. Der Rückgabewert läuft nach dem Festschreiben (Ereignisse, Broker).
func (h *Handler) mailinDecide(ctx context.Context, id, act, uid string) (func(), error) {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var mbID, from, fromName, subject, body, status string
	var received time.Time
	if err := tx.QueryRow(ctx, `SELECT mailbox_id::text, from_addr, from_name, subject, body, received_at, status FROM mailin_messages
		WHERE id = $1::uuid FOR UPDATE`, id).Scan(&mbID, &from, &fromName, &subject, &body, &received, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, uiError("Diese Mail gibt es nicht mehr.")
		}
		return nil, err
	}
	if status != mailinStatusRev {
		return nil, uiError("Diese Mail wurde schon entschieden.")
	}
	switch act {
	case "discard", "block", "blockdomain":
		if act == "block" || act == "blockdomain" {
			addr := mailin.NormAddr(from)
			if addr == "" {
				return nil, uiError("Der Absender hat keine gültige Adresse.")
			}
			key, reason := addr, "Aus der Prüfliste gesperrt"
			if act == "blockdomain" {
				var kerr error
				if key, kerr = mailin.BlockKey("@" + mailin.DomainOf(addr)); kerr != nil {
					return nil, uiError("Der Absender hat keine gültige Adresse.")
				}
				reason = "Domain aus der Prüfliste gesperrt"
			}
			if _, err := tx.Exec(ctx, `INSERT INTO mailin_blocked (address, reason, created_by) VALUES ($1, $3, $2::uuid)
				ON CONFLICT (address) DO NOTHING`, key, uid, reason); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE mailin_messages SET status = 'discarded', body = '', decided_by = $2::uuid, decided_at = now() WHERE id = $1::uuid`, id, uid); err != nil {
			return nil, err
		}
		if err := h.mailinDropFiles(ctx, tx, id); err != nil {
			return nil, err
		}
		return nil, tx.Commit(ctx)
	case "ticket", "fault":
		mb, err := h.mailinMailboxByID(ctx, mbID)
		if err != nil {
			return nil, err
		}
		res, err := h.mailinCreateTx(ctx, tx, mb, id, act, subject, body, from, fromName, received, "", uid)
		if err != nil {
			return nil, err
		}
		written, err := h.mailinDeliverTx(ctx, tx, id, res.RefType, res.RefID, uid)
		if err != nil {
			mailinRemoveFiles(written)
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			mailinRemoveFiles(written)
			return nil, err
		}
		return res.After, nil
	case "comment":
		var code string
		if err := tx.QueryRow(ctx, `SELECT reply_code FROM mailin_messages WHERE id = $1::uuid`, id).Scan(&code); err != nil {
			return nil, err
		}
		if code == "" {
			return nil, uiError("Diese Mail ist keine Antwort auf einen Vorgang.")
		}
		var refType, refID string
		if err := tx.QueryRow(ctx, `SELECT ref_type, ref_id::text FROM mailin_messages WHERE ref_code = $1 AND status = 'created' AND ref_id IS NOT NULL`,
			code).Scan(&refType, &refID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil, uiError("Der Vorgang zu dieser Antwort ist nicht mehr zu finden.")
			}
			return nil, err
		}
		if _, exists, err := h.mailinVorgangClosed(ctx, refType, refID); err != nil {
			return nil, err
		} else if !exists {
			return nil, uiError("Der Vorgang zu dieser Antwort ist nicht mehr zu finden.")
		}
		if h.recordArchived(ctx, refType, refID) {
			return nil, uiError("Der Vorgang ist archiviert – zuerst aus dem Archiv zurückholen.")
		}
		text := mailinCommentText(body, fromName, from, received, true)
		if err := h.mailinCommentTx(ctx, tx, id, refType, refID, uid, uid, text); err != nil {
			return nil, err
		}
		written, err := h.mailinDeliverTx(ctx, tx, id, refType, refID, uid)
		if err != nil {
			mailinRemoveFiles(written)
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			mailinRemoveFiles(written)
			return nil, err
		}
		return func() { h.mailinNotifyReply(context.WithoutCancel(ctx), refType, refID, uid) }, nil
	}
	return nil, uiError("Unbekannte Aktion.")
}

// mailinFillReplyTarget ermittelt zu einer Antwort in der Prüfliste den Vorgang (nur zur Anzeige und für den Knopf „Als Kommentar anhängen“).
func (h *Handler) mailinFillReplyTarget(ctx context.Context, lang string, m *mailinRow) error {
	var refType, refID string
	err := h.db.QueryRow(ctx, `SELECT ref_type, ref_id::text FROM mailin_messages WHERE ref_code = $1 AND status = 'created' AND ref_id IS NOT NULL`,
		m.ReplyCode).Scan(&refType, &refID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, exists, err := h.mailinVorgangClosed(ctx, refType, refID); err != nil || !exists {
		return err
	}
	switch refType {
	case "ticket":
		m.ReplyLink, m.ReplyKindText = "/tickets/"+refID, tr(lang, "Ticket")
	case "fault":
		m.ReplyLink, m.ReplyKindText = "/faults/"+refID, tr(lang, "Störung")
	}
	return nil
}

// mailinDropFiles löscht die Dateien verworfener Mails (nach dem Festschreiben ist es zu spät für Fehler, deshalb zuerst die Zeilen).
func (h *Handler) mailinDropFiles(ctx context.Context, tx pgx.Tx, msgID string) error {
	rows, err := tx.Query(ctx, `SELECT filepath FROM mailin_attachments WHERE message_id = $1::uuid AND filepath <> ''`, msgID)
	if err != nil {
		return err
	}
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		paths = append(paths, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE mailin_attachments SET filepath = '' WHERE message_id = $1::uuid`, msgID); err != nil {
		return err
	}
	for _, p := range paths {
		if strings.HasPrefix(filepath.ToSlash(p), mailinDir+"/") && !strings.Contains(p, "..") {
			_ = os.Remove(filepath.Join(attachments.UploadDir, filepath.FromSlash(p)))
		}
	}
	return nil
}

func mailinRemoveFiles(paths []string) {
	for _, p := range paths {
		_ = os.Remove(p)
	}
}

// ---- Einrichtung ----

func (h *Handler) mailinInfra(ctx context.Context) []mailinInfra {
	rows, err := h.db.Query(ctx, `SELECT id::text, name FROM infrastructure ORDER BY lower(name) LIMIT 500`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []mailinInfra
	for rows.Next() {
		var i mailinInfra
		if rows.Scan(&i.ID, &i.Name) == nil {
			out = append(out, i)
		}
	}
	return out
}

func (h *Handler) renderMailinSettings(w http.ResponseWriter, r *http.Request, form *mailinMailbox, status int, errText string) {
	lang := h.requestLang(r)
	d := MailinSettingsData{BaseData: h.baseData(r, "mailin-settings", "E-Mail-Eingang einrichten", "Vorgänge"), Error: errText,
		Configured: h.microsoftAppConfigured(), LastOKText: map[string]string{}}
	switch r.URL.Query().Get("ok") {
	case "saved":
		d.Message = tr(lang, "Gespeichert.")
	case "deleted":
		d.Message = tr(lang, "Postfach gelöscht.")
	case "check":
		d.Message = tr(lang, "Das Postfach ist lesbar.")
	case "poll":
		d.Message = tr(lang, "Abholung ausgeführt.")
	case "test":
		d.Message = tr(lang, "Testmail gesendet.")
	case "purged":
		d.Message = tr(lang, "Aufräumen ausgeführt.")
	case "blocked":
		d.Message = tr(lang, "Absender gesperrt.")
	case "unblocked":
		d.Message = tr(lang, "Sperre aufgehoben.")
	}
	ctx := r.Context()
	var err error
	if d.Boxes, err = h.mailinMailboxes(ctx); err != nil {
		componentLog("mailin").Error().Err(err).Msg("postfächer lesen")
		d.Error = tr(lang, "Die Postfächer konnten nicht gelesen werden. Bitte später erneut versuchen.")
	}
	if d.Blocked, err = h.mailinBlockedList(ctx); err != nil {
		componentLog("mailin").Error().Err(err).Msg("sperrliste lesen")
		d.Error = tr(lang, "Die Postfächer konnten nicht gelesen werden. Bitte später erneut versuchen.")
	}
	d.Keep, d.PurgeLast = h.mailinKeepSettings(ctx), h.mailinPurgeLastText(ctx, lang)
	for _, b := range d.Boxes {
		if b.LastOKAt != nil {
			d.LastOKText[b.ID] = b.LastOKAt.In(workLocation).Format("02.01.2006 15:04")
		}
	}
	if form == nil {
		q := r.URL.Query()
		if id := q.Get("id"); mailinIDRe.MatchString(id) {
			for i := range d.Boxes {
				if d.Boxes[i].ID == id {
					form = &d.Boxes[i]
				}
			}
		} else if q.Get("neu") == "1" {
			form = &mailinMailbox{PollMinutes: 2, DefaultKind: "ticket", FaultKeyword: true, StrictSender: true, TrustedAuthServ: "protection.outlook.com",
				MaxAttachmentMB: 10, MaxMailMB: 25, PerSenderHour: 20, ProcessedFolder: "PDH verarbeitet", AckEnabled: true,
				ReplyComment: true, FaultKeywords: "Störung, Storung"}
		}
	}
	if form != nil {
		d.Form = form
		d.Infra = h.mailinInfra(ctx)
	}
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "mailin_settings", d)
}

// MailinSettingsPage: GET /mailin/settings
func (h *Handler) MailinSettingsPage(w http.ResponseWriter, r *http.Request) {
	if !h.mailinMayAdmin(r) {
		http.Error(w, tr(h.requestLang(r), "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Administrator“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	h.renderMailinSettings(w, r, nil, http.StatusOK, "")
}

func mailinFormInt(r *http.Request, key string, def int) int {
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(r.PostFormValue(key)), "%d", &n); err != nil {
		return def
	}
	return n
}

func parseMailinForm(r *http.Request) (mailinMailbox, error) {
	m := mailinMailbox{
		ID:              strings.TrimSpace(r.PostFormValue("id")),
		Name:            strings.TrimSpace(r.PostFormValue("name")),
		Address:         strings.ToLower(strings.TrimSpace(r.PostFormValue("address"))),
		Enabled:         r.PostFormValue("enabled") == "on",
		PollMinutes:     mailinFormInt(r, "poll_minutes", 2),
		DefaultKind:     r.PostFormValue("default_kind"),
		FaultKeyword:    r.PostFormValue("fault_keyword") == "on",
		StrictSender:    r.PostFormValue("strict_sender") == "on",
		TrustedAuthServ: strings.ToLower(strings.TrimSpace(r.PostFormValue("trusted_authserv"))),
		MaxAttachmentMB: mailinFormInt(r, "max_attachment_mb", 10),
		MaxMailMB:       mailinFormInt(r, "max_mail_mb", 25),
		PerSenderHour:   mailinFormInt(r, "per_sender_hour", 20),
		ClamdAddr:       strings.TrimSpace(r.PostFormValue("clamd_addr")),
		ProcessedFolder: strings.TrimSpace(r.PostFormValue("processed_folder")),
		AckEnabled:      r.PostFormValue("ack_enabled") == "on",
		AckText:         strings.TrimSpace(r.PostFormValue("ack_text")),
		ReplyComment:    r.PostFormValue("reply_comment") == "on",
		ReplyClosed:     r.PostFormValue("reply_closed") == "on",
	}
	fw, ferr := mailin.SplitKeywords(r.PostFormValue("fault_keywords"))
	tw, terr := mailin.SplitKeywords(r.PostFormValue("ticket_keywords"))
	m.FaultKeywords, m.TicketKeywords = mailin.JoinKeywords(fw), mailin.JoinKeywords(tw)
	m.DefaultInfrastructure = strings.TrimSpace(r.PostFormValue("default_infrastructure_id"))
	switch {
	case ferr != nil || terr != nil:
		return m, uiError("Schlüsselwörter: höchstens 20 Wörter je Art, jedes bis 40 Zeichen.")
	case m.Name == "" || len([]rune(m.Name)) > 100:
		return m, uiError("Bitte einen Namen (bis 100 Zeichen) angeben.")
	case func() bool { a, err := mail.ParseAddress(m.Address); return err != nil || a.Address != m.Address }():
		return m, uiError("Bitte die Adresse des Postfachs als E-Mail-Adresse angeben.")
	case m.PollMinutes < 1 || m.PollMinutes > 30:
		return m, uiError("Der Takt liegt zwischen 1 und 30 Minuten.")
	case m.DefaultKind != "ticket" && m.DefaultKind != "fault":
		return m, uiError("Bitte Ticket oder Störung als Vorgabe wählen.")
	case m.MaxAttachmentMB < 1 || m.MaxAttachmentMB > 50:
		return m, uiError("Die Anhanggröße liegt zwischen 1 und 50 MB.")
	case m.MaxMailMB < 1 || m.MaxMailMB > 100:
		return m, uiError("Die Mailgröße liegt zwischen 1 und 100 MB.")
	case m.PerSenderHour < 1 || m.PerSenderHour > 1000:
		return m, uiError("Das Limit je Absender liegt zwischen 1 und 1000 Mails pro Stunde.")
	case m.ProcessedFolder == "" || len([]rune(m.ProcessedFolder)) > 100 || strings.ContainsAny(m.ProcessedFolder, "\r\n/\\"):
		return m, uiError("Bitte einen Ordnernamen ohne Schrägstriche angeben.")
	case m.TrustedAuthServ == "" || strings.ContainsAny(m.TrustedAuthServ, " \r\n;,"):
		return m, uiError("Bitte den Namen des vertrauten Prüfservers angeben (z. B. protection.outlook.com).")
	case len([]rune(m.AckText)) > 2000:
		return m, uiError("Der Text der Eingangsbestätigung ist zu lang.")
	case m.ClamdAddr != "" && !strings.HasPrefix(m.ClamdAddr, "unix:") && !strings.Contains(m.ClamdAddr, ":"):
		return m, uiError("Die Adresse des Virenscanners lautet „host:port“ oder „unix:/pfad“.")
	case m.DefaultInfrastructure != "" && !mailinIDRe.MatchString(m.DefaultInfrastructure):
		return m, uiError("Die Anlage ist ungültig.")
	}
	return m, nil
}

// MailinSettingsSave: POST /mailin/settings
func (h *Handler) MailinSettingsSave(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	if !h.mailinMayAdmin(r) {
		http.Error(w, tr(lang, "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Administrator“ in allen Abteilungen."), http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, tr(lang, "Formular konnte nicht gelesen werden."), http.StatusBadRequest)
		return
	}
	m, err := parseMailinForm(r)
	if err == nil {
		args := []any{m.Name, m.Address, m.Enabled, m.PollMinutes, m.DefaultKind, m.FaultKeyword, m.StrictSender, m.TrustedAuthServ,
			m.MaxAttachmentMB, m.MaxMailMB, m.PerSenderHour, m.ClamdAddr, m.ProcessedFolder, m.AckEnabled, m.AckText, m.DefaultInfrastructure,
			m.ReplyComment, m.ReplyClosed, m.FaultKeywords, m.TicketKeywords}
		if m.ID == "" {
			_, err = h.db.Exec(r.Context(), `INSERT INTO mailin_mailboxes (name, address, enabled, poll_minutes, default_kind, fault_keyword, strict_sender,
				trusted_authserv, max_attachment_mb, max_mail_mb, per_sender_hour, clamd_addr, processed_folder, ack_enabled, ack_text, default_infrastructure_id,
				reply_comment, reply_closed, fault_keywords, ticket_keywords)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, NULLIF($16, '')::uuid, $17, $18, $19, $20)`, args...)
		} else if !mailinIDRe.MatchString(m.ID) {
			http.NotFound(w, r)
			return
		} else {
			_, err = h.db.Exec(r.Context(), `UPDATE mailin_mailboxes SET name = $2, address = $3, enabled = $4, poll_minutes = $5, default_kind = $6,
				fault_keyword = $7, strict_sender = $8, trusted_authserv = $9, max_attachment_mb = $10, max_mail_mb = $11, per_sender_hour = $12,
				clamd_addr = $13, processed_folder = $14, ack_enabled = $15, ack_text = $16, default_infrastructure_id = NULLIF($17, '')::uuid,
				reply_comment = $18, reply_closed = $19, fault_keywords = $20, ticket_keywords = $21,
				updated_at = now() WHERE id = $1::uuid`, append([]any{m.ID}, args...)...)
		}
		if err != nil && strings.Contains(err.Error(), "mailin_mailboxes_address") {
			err = uiError("Dieses Postfach ist schon eingerichtet.")
		}
	}
	if err != nil {
		h.renderMailinSettings(w, r, &m, http.StatusConflict, tr(lang, plainErr(err)))
		return
	}
	http.Redirect(w, r, "/mailin/settings?ok=saved", http.StatusSeeOther)
}

// MailinSettingsAction: POST /mailin/settings/{id}/check|poll|testmail|delete
func (h *Handler) MailinSettingsAction(act string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		lang := h.requestLang(r)
		if !h.mailinMayAdmin(r) {
			http.Error(w, tr(lang, "Keine Berechtigung: Dafür brauchst du das Recht „E-Mail-Eingang: Administrator“ in allen Abteilungen."), http.StatusForbidden)
			return
		}
		id := chi.URLParam(r, "id")
		if !mailinIDRe.MatchString(id) {
			http.NotFound(w, r)
			return
		}
		mb, err := h.mailinMailboxByID(r.Context(), id)
		if err != nil {
			h.renderMailinSettings(w, r, nil, http.StatusNotFound, tr(lang, "Dieses Postfach gibt es nicht mehr."))
			return
		}
		ok := act
		switch act {
		case "check":
			err = h.mailinCheck(r.Context(), mb)
		case "poll":
			_, err = h.mailinRun(r.Context(), mb)
		case "testmail":
			ok = "test"
			to := strings.TrimSpace(getUser(r).Email)
			if to == "" {
				err = uiError("An deinem Benutzer ist keine E-Mail-Adresse hinterlegt.")
			} else {
				err = h.mailinTestMail(r.Context(), mb, to)
			}
		case "delete":
			ok = "deleted"
			_, err = h.db.Exec(r.Context(), `DELETE FROM mailin_mailboxes WHERE id = $1::uuid`, id)
		}
		if err != nil {
			h.renderMailinSettings(w, r, nil, http.StatusBadGateway, tr(lang, plainErr(err)))
			return
		}
		http.Redirect(w, r, "/mailin/settings?ok="+ok, http.StatusSeeOther)
	}
}
