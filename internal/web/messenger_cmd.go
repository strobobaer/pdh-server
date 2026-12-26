package web

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"pdh/internal/core/messenger"
	recorigin "pdh/internal/core/origin"
	"pdh/internal/core/urgency"
	"pdh/internal/core/vorgnr"
)

// Telegram M2 (0.82.369): Befehle und Antworten gekoppelter Personen im Chat.
//
//	/status   die eigenen offenen Vorgänge (zugewiesen oder selbst gemeldet), nach Dringlichkeit, höchstens 10
//	/melden    kleiner Dialog: Anlage suchen und wählen, Art (Störung/Ticket), Kurztext → legt den Vorgang an
//	Antwort    wer auf eine Bot-Nachricht zu einem Vorgang antwortet, schreibt einen Kommentar an diesen Vorgang
//
// Immer die Rechte der gekoppelten Person wie in der Oberfläche (Abteilung, Anlage im Bau, Recht am Datensatz).
// Eingaben sind fremder Text: nie als Befehl, SQL oder Markup ausgewertet, immer bereinigt und gekürzt. Es gibt nie
// parse_mode (die Antworten sind reiner Text). Der Dialog liegt nur im Arbeitsspeicher; nichts davon im Protokoll.

const (
	msgrDialogTTL  = 15 * time.Minute
	msgrStatusMax  = 10
	msgrAssetPick  = 6 // Treffer in der Auswahl
	msgrAssetQuery = 60
	msgrReportPerm = "messenger.report"
)

// Bremsen (Prozessspeicher, je Kopplung bzw. Person).
var (
	msgrInRate      = messenger.NewLimiter(20, time.Minute) // Nachrichten je Kopplung; Überschuss wird still verworfen
	msgrReportRate  = messenger.NewLimiter(5, time.Hour)    // angelegte Meldungen je Person
	msgrCommentRate = messenger.NewLimiter(30, time.Hour)   // Kommentare je Person
)

// msgrSession: alles, was die Befehle von der Kopplung des Absenders brauchen.
type msgrSession struct {
	row     msgrChannelRow
	linkID  string
	uid     string
	role    string
	lang    string
	say     func(text string) string // sendet an den Chat, liefert die Kennung der Nachricht ("" bei Fehler)
	setKind func(string)             // Art des Eingangs für den Duplikatschutz (nie der Text)
}

// msgrDialog: Stand des /melden-Dialogs.
type msgrDialog struct {
	step      string // asset | pick | kind | text
	cands     []msgrAssetCand
	assetID   string
	assetName string
	kind      string // fault | ticket
	expires   time.Time
}

type msgrAssetCand struct{ ID, Name string }

func (h *Handler) msgrDialogGet(linkID string) *msgrDialog {
	h.messenger.mu.Lock()
	defer h.messenger.mu.Unlock()
	d := h.messenger.dialogs[linkID]
	if d != nil && time.Now().After(d.expires) {
		delete(h.messenger.dialogs, linkID)
		return nil
	}
	return d
}

func (h *Handler) msgrDialogSet(linkID string, d *msgrDialog) {
	h.messenger.mu.Lock()
	defer h.messenger.mu.Unlock()
	if h.messenger.dialogs == nil {
		h.messenger.dialogs = map[string]*msgrDialog{}
	}
	if d == nil {
		delete(h.messenger.dialogs, linkID)
		return
	}
	d.expires = time.Now().Add(msgrDialogTTL)
	if len(h.messenger.dialogs) > 5000 { // abgelaufene wegräumen
		for k, v := range h.messenger.dialogs {
			if time.Now().After(v.expires) {
				delete(h.messenger.dialogs, k)
			}
		}
	}
	h.messenger.dialogs[linkID] = d
}

// messengerLinked bearbeitet eine Nachricht einer gekoppelten, aktiven Person (außer /stopp und Kopplung).
func (h *Handler) messengerLinked(ctx context.Context, s msgrSession, u messenger.Update) {
	now := time.Now()
	if msgrInRate.Blocked(s.linkID, now) {
		return // zu viele Nachrichten in einer Minute: verworfen, ohne Antwort
	}
	msgrInRate.Fail(s.linkID, now)

	name, arg, known := messenger.ParseCommand(u.Text)
	if strings.HasPrefix(strings.TrimSpace(u.Text), "/") {
		switch {
		case !known || name == messenger.CmdHelp || name == messenger.CmdStart:
			s.setKind("hilfe")
			s.say(messenger.Bot(s.lang, "help"))
		case name == messenger.CmdStatus:
			s.setKind("status")
			s.say(h.msgrStatusText(ctx, s))
		case name == messenger.CmdReport:
			s.setKind("melden")
			h.msgrReportStart(ctx, s, arg)
		case name == messenger.CmdCancel:
			s.setKind("abbrechen")
			if h.msgrDialogGet(s.linkID) != nil {
				h.msgrDialogSet(s.linkID, nil)
				s.say(messenger.Bot(s.lang, "cancelled"))
			} else {
				s.say(messenger.Bot(s.lang, "nodialog"))
			}
		}
		return
	}
	if u.ReplyTo != "" { // Antwort auf eine Bot-Nachricht: Kommentar
		s.setKind("antwort")
		h.msgrReplyComment(ctx, s, u)
		return
	}
	if d := h.msgrDialogGet(s.linkID); d != nil {
		s.setKind("dialog")
		h.msgrReportStep(ctx, s, d, u)
		return
	}
	s.setKind("hilfe")
	s.say(messenger.Bot(s.lang, "help"))
}

// ── /status ──────────────────────────────────────────────────────────────────

// msgrKinds: Vorgangsarten, die die Person sehen darf (Ansichtsrecht wie in der App; Aufgaben ohne Recht).
func (h *Handler) msgrKinds(uid, role string, only ...string) []string {
	var out []string
	for _, k := range []string{"fault", "ticket", "task", "maintenance"} {
		if len(only) > 0 {
			ok := false
			for _, o := range only {
				ok = ok || o == k
			}
			if !ok {
				continue
			}
		}
		if p := appViewPerm[k]; p == "" || (h.rbac != nil && h.rbac.HasPermissionForUser(uid, role, p)) {
			out = append(out, k)
		}
	}
	return out
}

// msgrReportedOpen: offene Störungen und Tickets, die die Person selbst gemeldet hat (mit derselben Sicht wie die
// zugewiesenen in myOpenWork: Ansichtsrecht der Art, Abteilung, Anlage im Bau).
func (h *Handler) msgrReportedOpen(ctx context.Context, uid, role string, limit int) ([]myWorkRow, error) {
	scope := h.scopeForUserID(ctx, uid)
	var out []myWorkRow
	for _, k := range h.msgrKinds(uid, role, "fault", "ticket") {
		cond, args := sightSQL(scope, k, "r", 1)
		art, table, prio, open := vorgnr.Stoerung, "faults", "r.severity", `'detected','analyzing','in_progress','pending'`
		if k == "ticket" {
			art, table, prio, open = vorgnr.Ticket, "tickets", "r.priority", `'open','in_progress','pending'`
		}
		rows, err := h.db.Query(ctx, `SELECT '`+k+`', r.id::text, `+vorgnr.SQL(art, "r")+`, r.title::text, r.status::text, `+prio+`::text,
				COALESCE(i.id::text, ''), COALESCE(i.name, ''), r.due_date::date, r.updated_at
			FROM `+table+` r LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
			WHERE r.created_by = $1::uuid AND r.status IN (`+open+`) AND r.archived_at IS NULL`+cond+` LIMIT `+strconv.Itoa(limit),
			append([]any{uid}, args...)...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var w myWorkRow
			if err := rows.Scan(&w.Type, &w.ID, &w.Number, &w.Title, &w.Status, &w.Priority, &w.AssetID, &w.AssetName, &w.Due, &w.UpdatedAt); err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, w)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}
// msgrStatusText baut die Antwort auf /status.
func (h *Handler) msgrStatusText(ctx context.Context, s msgrSession) string {
	if h.db == nil {
		return messenger.Bot(s.lang, "statusfail")
	}
	assigned, err := h.myOpenWork(ctx, s.uid, h.msgrKinds(s.uid, s.role), 200)
	if err != nil {
		componentLog("messenger").Warn().Err(err).Msg("messenger: status lesen")
		return messenger.Bot(s.lang, "statusfail")
	}
	mine, err := h.msgrReportedOpen(ctx, s.uid, s.role, 200)
	if err != nil {
		componentLog("messenger").Warn().Err(err).Msg("messenger: status lesen")
		return messenger.Bot(s.lang, "statusfail")
	}
	return h.msgrStatusFormat(ctx, s, mergeWork(assigned, mine))
}

// mergeWork: eine Liste ohne Doppelte (nach Kennung), geordnet nach der zentralen Dringlichkeit.
func mergeWork(lists ...[]myWorkRow) []myWorkRow {
	seen := map[string]bool{}
	var out []myWorkRow
	for _, l := range lists {
		for _, w := range l {
			if !seen[w.Type+":"+w.ID] {
				seen[w.Type+":"+w.ID] = true
				out = append(out, w)
			}
		}
	}
	urgency.Sort(out, func(w myWorkRow) urgency.Item { return w.urgencyItem() })
	return out
}

func (h *Handler) msgrStatusFormat(ctx context.Context, s msgrSession, list []myWorkRow) string {
	if len(list) == 0 {
		return messenger.Bot(s.lang, "statusnone")
	}
	base := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/")
	var b strings.Builder
	b.WriteString(messenger.Botf(s.lang, "statushead", "{n}", strconv.Itoa(len(list))))
	for i, w := range list {
		if i >= msgrStatusMax {
			b.WriteString("\n" + messenger.Botf(s.lang, "statusmore", "{n}", strconv.Itoa(len(list)-msgrStatusMax)))
			break
		}
		refType := w.Type
		if refType == "maintenance" {
			refType = "maintenance_task"
		}
		line := "\n• " + w.Number + " " + messenger.TypeLabel(s.lang, refType)
		if urgency.High(w.Priority) {
			line += ", " + messenger.Bot(s.lang, "statushigh")
		}
		if w.Due != nil {
			line += ", " + messenger.Bot(s.lang, "statusdue") + " " + w.Due.Format("02.01.")
		}
		if s.row.ShowTitles { // Titel nur mit dem Schalter des Betriebs („Titel in Nachrichten“)
			if t := messenger.CleanInput(w.Title, 60); t != "" {
				line += ": " + t
			}
		}
		if mi, ok := recordModules[refType]; ok && base != "" {
			line += "\n  " + base + mi.Path + w.ID
		}
		b.WriteString(line)
	}
	return messenger.Clip(b.String(), messenger.MaxTextLen)
}

// ── /melden ──────────────────────────────────────────────────────────────────

// msgrMayReport: darf die Person an dieser Anlage eine Störung (fault) oder ein Ticket (ticket) melden? Wie die
// kurze Meldung am Anlagen-Scan (scanMayReport), nur ohne Anfrage: Recht am Datensatz (Abteilung, Anlage im Bau),
// Abteilungssicht der Person; Betrachter melden nie. Dazu das Recht messenger.report.
func (h *Handler) msgrMayReport(ctx context.Context, uid, role, kind, assetID string) bool {
	if h.db == nil || h.rbac == nil || uid == "" || role == "viewer" || !h.rbac.HasPermissionForUser(uid, role, msgrReportPerm) {
		return false
	}
	if (kind == "fault" && h.faults == nil) || (kind == "ticket" && h.tickets == nil) {
		return false
	}
	ck, ok := copilotKindByKey(kind)
	if !ok || (kind != "fault" && kind != "ticket") {
		return false
	}
	if !h.recordPermFor(ctx, uid, role, ck.Perm, "infrastructure", assetID) &&
		!h.recordPermFor(ctx, uid, role, strings.Replace(ck.Perm, ".view", ".edit", 1), "infrastructure", assetID) {
		return false
	}
	scope, err := h.deptScopeForErr(ctx, uid, role)
	if err != nil {
		return false
	}
	if ok, err := h.appInfraInScope(ctx, scope, assetID); err != nil || !ok { // Abteilungsbereich der Anlage wie in der App
		return false
	}
	return !h.recordLocked(ctx, uid, role, "infrastructure", assetID)
}

// msgrKindsFor: Arten, die die Person an der Anlage melden darf (Reihenfolge: Störung, Ticket).
func (h *Handler) msgrKindsFor(ctx context.Context, uid, role, assetID string) []string {
	var out []string
	for _, k := range []string{"fault", "ticket"} {
		if h.msgrMayReport(ctx, uid, role, k, assetID) {
			out = append(out, k)
		}
	}
	return out
}

// likeEscape macht aus einem Suchtext ein LIKE-Muster ohne Sonderzeichen („%“, „_“, „\“ gelten wörtlich).
func likeEscape(q string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
}

// msgrFindAssets sucht Anlagen nach Namen – nur sichtbare (ausgeblendete fehlen samt Unterbaum) im Abteilungsbereich der
// Person (wie die Anlagenliste der App, AppAssetsAPI) und nur solche, an denen sie melden darf. Name = Pfad „Halle › Presse 3“.
func (h *Handler) msgrFindAssets(ctx context.Context, uid, role, q string) []msgrAssetCand {
	q = messenger.CleanInput(q, msgrAssetQuery)
	if q == "" {
		return nil
	}
	scope, err := h.deptScopeForErr(ctx, uid, role)
	if err != nil {
		return nil
	}
	scopeAll, deps := true, []string{}
	if d := scope.deptList(); d != nil {
		scopeAll, deps = false, d
	}
	rows, err := h.db.Query(ctx, `
		WITH RECURSIVE tree AS (
			SELECT id, name::text AS name, name::text AS path FROM infrastructure WHERE parent_id IS NULL AND hidden_at IS NULL
			UNION ALL
			SELECT c.id, c.name::text, tree.path || ' › ' || c.name
			  FROM infrastructure c JOIN tree ON c.parent_id = tree.id
			 WHERE c.hidden_at IS NULL
		)
		SELECT t.id::text, t.path FROM tree t
		 WHERE t.name ILIKE '%' || $1 || '%' ESCAPE '\'
		   AND ($2::bool
		        OR NOT EXISTS (SELECT 1 FROM infrastructure_department d WHERE d.infrastructure_id = t.id)
		        OR t.id IN (SELECT d.infrastructure_id FROM infrastructure_department d WHERE d.department_id::text = ANY($3)))
		 ORDER BY length(t.name), lower(t.path), t.id LIMIT 24`, likeEscape(q), scopeAll, deps)
	if err != nil {
		componentLog("messenger").Warn().Err(err).Msg("messenger: anlagen suchen")
		return nil
	}
	var all []msgrAssetCand
	for rows.Next() {
		var c msgrAssetCand
		if rows.Scan(&c.ID, &c.Name) == nil {
			all = append(all, c)
		}
	}
	rows.Close()
	var out []msgrAssetCand
	for _, c := range all {
		if len(out) >= msgrAssetPick {
			break
		}
		if len(h.msgrKindsFor(ctx, uid, role, c.ID)) > 0 {
			out = append(out, c)
		}
	}
	return out
}
// msgrReportStart beginnt den Dialog. Ohne Recht keine Frage, nur die Absage.
func (h *Handler) msgrReportStart(ctx context.Context, s msgrSession, arg string) {
	if h.db == nil || h.rbac == nil || s.role == "viewer" || !h.rbac.HasPermissionForUser(s.uid, s.role, msgrReportPerm) || (h.faults == nil && h.tickets == nil) {
		s.say(messenger.Bot(s.lang, "noreport"))
		return
	}
	d := &msgrDialog{step: "asset"}
	h.msgrDialogSet(s.linkID, d)
	if arg = messenger.CleanInput(arg, msgrAssetQuery); arg != "" {
		h.msgrReportStep(ctx, s, d, messenger.Update{Text: arg})
		return
	}
	s.say(messenger.Bot(s.lang, "askasset"))
}

// msgrReportStep: ein Schritt des Dialogs mit der Eingabe der Person.
func (h *Handler) msgrReportStep(ctx context.Context, s msgrSession, d *msgrDialog, u messenger.Update) {
	text := messenger.CleanInput(u.Text, messenger.MaxInputLen)
	switch d.step {
	case "pick":
		if n, err := strconv.Atoi(text); err == nil && n >= 1 && n <= len(d.cands) {
			h.msgrChooseAsset(ctx, s, d, d.cands[n-1])
			return
		}
		fallthrough // keine Nummer: gilt als neue Suche
	case "asset":
		if text == "" {
			s.say(messenger.Bot(s.lang, "askasset"))
			return
		}
		cands := h.msgrFindAssets(ctx, s.uid, s.role, text)
		switch len(cands) {
		case 0:
			s.say(messenger.Bot(s.lang, "assetnone"))
		case 1:
			h.msgrChooseAsset(ctx, s, d, cands[0])
		default:
			d.step, d.cands = "pick", cands
			h.msgrDialogSet(s.linkID, d)
			var l strings.Builder
			for i, c := range cands {
				if i > 0 {
					l.WriteString("\n")
				}
				l.WriteString(strconv.Itoa(i+1) + ") " + messenger.CleanInput(c.Name, 80))
			}
			s.say(messenger.Botf(s.lang, "assetpick", "{list}", l.String()))
		}
	case "kind":
		switch strings.ToLower(text) {
		case "1", "störung", "stoerung", "fault":
			d.kind = "fault"
		case "2", "ticket":
			d.kind = "ticket"
		default:
			s.say(messenger.Botf(s.lang, "askkind", "{asset}", messenger.CleanInput(d.assetName, 80)))
			return
		}
		d.step = "text"
		h.msgrDialogSet(s.linkID, d)
		s.say(messenger.Botf(s.lang, "asktext", "{asset}", messenger.CleanInput(d.assetName, 80)))
	case "text":
		if utf8.RuneCountInString(text) < easyCommentMinLen {
			s.say(messenger.Bot(s.lang, "textshort"))
			return
		}
		h.msgrCreate(ctx, s, d, text, u.Media)
	}
}

// msgrChooseAsset merkt die Anlage und fragt die Art (nur wenn beide erlaubt sind) bzw. den Text.
func (h *Handler) msgrChooseAsset(ctx context.Context, s msgrSession, d *msgrDialog, c msgrAssetCand) {
	kinds := h.msgrKindsFor(ctx, s.uid, s.role, c.ID)
	if len(kinds) == 0 { // Recht inzwischen weg
		h.msgrDialogSet(s.linkID, nil)
		s.say(messenger.Bot(s.lang, "noreport"))
		return
	}
	d.assetID, d.assetName, d.cands = c.ID, c.Name, nil
	asset := messenger.CleanInput(c.Name, 80)
	if len(kinds) == 1 {
		d.kind, d.step = kinds[0], "text"
		h.msgrDialogSet(s.linkID, d)
		s.say(messenger.Botf(s.lang, "asktext", "{asset}", asset))
		return
	}
	d.step = "kind"
	h.msgrDialogSet(s.linkID, d)
	s.say(messenger.Botf(s.lang, "askkind", "{asset}", asset))
}

// msgrCreate legt den Vorgang an (im Namen der Person, Herkunft „Telegram“) und bestätigt mit der Vorgangsnummer.
func (h *Handler) msgrCreate(ctx context.Context, s msgrSession, d *msgrDialog, text string, media bool) {
	now := time.Now()
	if msgrReportRate.Blocked(s.uid, now) {
		h.msgrDialogSet(s.linkID, nil)
		s.say(messenger.Bot(s.lang, "reportrate"))
		return
	}
	// Rechte jetzt noch einmal prüfen (Dialog kann einige Minuten alt sein)
	if !h.msgrMayReport(ctx, s.uid, s.role, d.kind, d.assetID) {
		h.msgrDialogSet(s.linkID, nil)
		s.say(messenger.Bot(s.lang, "noreport"))
		return
	}
	msgrReportRate.Fail(s.uid, now)
	h.msgrDialogSet(s.linkID, nil)
	title := text
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = title[:i]
	}
	if utf8.RuneCountInString(title) > 80 {
		title = string([]rune(title)[:79]) + "…"
	}
	desc := text + "\n\n" + "Gemeldet per Telegram."
	id, err := h.reportCreate(ctx, d.kind, "running", strings.TrimSpace(title), desc, []string{}, d.assetID, s.uid, recorigin.Telegram, "")
	if err != nil {
		componentLog("messenger").Error().Err(err).Str("art", d.kind).Msg("messenger: meldung anlegen")
		s.say(messenger.Bot(s.lang, "createfail"))
		return
	}
	h.msgrLog(ctx, s.row.Kind, "reported", s.uid, s.uid, d.kind)
	nr := h.recordNumber(ctx, d.kind, id)
	if nr == "" {
		nr = messenger.TypeLabel(s.lang, d.kind)
	}
	link := ""
	if mi, ok := recordModules[d.kind]; ok {
		if base := strings.TrimRight(strings.TrimSpace(h.mailConfig().PublicURL), "/"); base != "" {
			link = "\n" + base + mi.Path + id
		}
	}
	msg := messenger.Botf(s.lang, "created", "{nr}", nr, "{link}", link)
	if media {
		msg += "\n" + messenger.Bot(s.lang, "media")
	}
	if ext := s.say(msg); ext != "" {
		h.msgrRememberSent(ctx, s.linkID, "report", d.kind, id, ext)
	}
}

// msgrRememberSent merkt eine vom Bot gesendete Nachricht zu einem Vorgang, damit eine Antwort darauf als Kommentar
// ankommt (gleiche Tabelle wie die Hinweise).
func (h *Handler) msgrRememberSent(ctx context.Context, linkID, event, refType, refID, ext string) {
	if _, err := h.db.Exec(ctx, `INSERT INTO messenger_outbox (link_id, event_kind, ref_type, ref_id, state, sent_at, ext_id, dedupe_key)
		VALUES ($1::uuid, $2, $3, $4::uuid, 'sent', now(), $5, $6) ON CONFLICT (link_id, dedupe_key) DO NOTHING`,
		linkID, event, refType, refID, ext, event+":"+refType+":"+refID); err != nil {
		componentLog("messenger").Warn().Err(err).Msg("messenger: gesendete nachricht nicht gemerkt")
	}
}

// ── Antwort = Kommentar ──────────────────────────────────────────────────────

// msgrMayComment: darf die Person diesen Vorgang kommentieren? Sicht und Recht wie in der Oberfläche: der Vorgang liegt
// in ihrer Abteilungssicht und nicht an einer gesperrten Anlage im Bau (canViewRecAs), dazu das Ansichtsrecht bzw.
// bei Aufgaben und Wartung das Bearbeiten-Recht in der Abteilung des Vorgangs – oder Beteiligung. Betrachter nie;
// archivierte Vorgänge nicht.
func (h *Handler) msgrMayComment(ctx context.Context, uid, role, key, id string) bool {
	cm, ok := commentModules[key]
	if !ok || h.db == nil || h.rbac == nil || uid == "" || role == "viewer" || !h.rbac.HasPermissionForUser(uid, role, msgrReportPerm) {
		return false
	}
	var exists bool
	if h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+cm.Table+` WHERE id = $1::uuid)`, id).Scan(&exists) != nil || !exists {
		return false
	}
	scope, err := h.deptScopeForErr(ctx, uid, role)
	if err != nil || !h.recordInScope(ctx, scope, key, id) || !h.canViewRecAs(ctx, uid, key, id) {
		return false
	}
	perm := ""
	switch key {
	case "fault":
		perm = "faults.view"
	case "ticket":
		perm = "tickets.view"
	case "task", "maintenance_task":
		perm = recordPerms[key][0]
	}
	if perm != "" && !h.recordPermFor(ctx, uid, role, perm, key, id) && !h.recordInvolved(ctx, uid, key, id) {
		return false
	}
	return !h.recordArchived(ctx, key, id)
}

// msgrReplyComment legt aus der Antwort auf eine Bot-Nachricht einen Kommentar an. Die Bot-Nachricht muss dieser
// Kopplung gehört haben (messenger_outbox, Kennung der Nachricht) und zu einem Vorgang gehören.
func (h *Handler) msgrReplyComment(ctx context.Context, s msgrSession, u messenger.Update) {
	var refType, refID string
	err := h.db.QueryRow(ctx, `SELECT ref_type, ref_id::text FROM messenger_outbox
		WHERE link_id = $1::uuid AND ext_id = $2 AND state = 'sent' AND ref_id IS NOT NULL ORDER BY sent_at DESC LIMIT 1`,
		s.linkID, u.ReplyTo).Scan(&refType, &refID)
	cm, known := commentModules[refType]
	if err != nil || !known || cm.Add == nil {
		s.say(messenger.Bot(s.lang, "replyunknown"))
		return
	}
	text := messenger.CleanInput(u.Text, messenger.MaxInputLen)
	if utf8.RuneCountInString(text) < 1 {
		s.say(messenger.Bot(s.lang, "textshort"))
		return
	}
	now := time.Now()
	if msgrCommentRate.Blocked(s.uid, now) {
		s.say(messenger.Bot(s.lang, "slow"))
		return
	}
	if !h.msgrMayComment(ctx, s.uid, s.role, refType, refID) {
		s.say(messenger.Bot(s.lang, "commentno"))
		return
	}
	msgrCommentRate.Fail(s.uid, now)
	// Herkunft sichtbar: Kommentare haben keine Herkunftsspalte, daher steht „(über Telegram)“ vor dem Text
	if err := cm.Add(h, ctx, refID, s.uid, messenger.Bot("de", "via")+" "+text); err != nil {
		componentLog("messenger").Error().Err(err).Str("modul", refType).Msg("messenger: kommentar eintragen")
		s.say(messenger.Bot(s.lang, "commentfail"))
		return
	}
	h.msgrLog(ctx, s.row.Kind, "commented", s.uid, s.uid, refType)
	nr := h.recordNumber(ctx, refType, refID)
	if nr == "" {
		nr = messenger.TypeLabel(s.lang, refType)
	}
	msg := messenger.Botf(s.lang, "commentok", "{nr}", nr)
	if u.Media {
		msg += "\n" + messenger.Bot(s.lang, "media")
	}
	s.say(msg)
}
