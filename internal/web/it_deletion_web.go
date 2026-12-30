package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/itdelete"
	"pdh/internal/core/users"
	"pdh/internal/modules/it"
)

// Seiten und Wege zum Löschen von IT-Assets (it_deletion.go). Bestätigt wird nur im Browser an der eigenen Sitzung, mit Grund und
// Kennwort – auch bei einem einzelnen Gerät, weil Vorgänge mitgehen. Wer kein Kennwort hat, braucht eine frische Anmeldung.

const (
	itDelListPage   = "it-deletions"
	itDelDetailPage = "it-deletion"
	itDelReasonMax  = 300
)

var itDelStates = map[string][2]string{
	"vorschau": {"Übersicht", "b-gray"}, "laeuft": {"läuft", "b-blue"}, "fertig": {"fertig", "b-green"},
	"abgebrochen": {"abgebrochen", "b-amber"}, "fehlgeschlagen": {"fehlgeschlagen", "b-red"}, "vorgemerkt": {"vorgemerkt", "b-amber"},
}

var itDelAssetStates = map[string][2]string{
	"geloescht": {"gelöscht", "b-green"}, "teilweise": {"teilweise", "b-amber"}, "bleibt": {"bleibt", "b-gray"}, "vorgemerkt": {"vorgemerkt", "b-amber"},
	"offen": {"nicht bearbeitet", "b-gray"}, "aufgehoben": {"aufgehoben", "b-gray"}, "neu_vorgemerkt": {"neu vorgemerkt", "b-gray"},
	"spaeter_geloescht": {"inzwischen gelöscht", "b-gray"},
}

var itDelKinds = map[string]string{"ticket": "Ticket", "fault": "Störung", "task": "Aufgabe", "maintenance_task": "Wartung"}

// itDelHead: ein Auftrag im Kopf der Seite und in der Liste.
type itDelHead struct {
	ID, State, StateLabel, StateClass string
	Origin, Mode, Filter              string
	UserID, UserName, Reason          string
	Backup, Message                   string
	Skipped                           int
	At                                string
	Created, Expires                  time.Time
	Finished                          *time.Time
	Total, Done                       int  // Geräte; Done = gelöscht (im Recht der Person)
	Ended                             bool // vorgemerkt gewesen, die Vormerkung gilt nicht mehr (settle)
}

type itDelItemView struct {
	Kind, Number, Title, Why string
	Files                    int // Dateien, die mitgelöscht werden
}

type itDelGroup struct {
	Label string
	Items []itDelItemView
}

type itDelAssetView struct {
	ID, Name, Serial, Why, Note   string // Note: die Vormerkung gilt nicht mehr
	State, StateLabel, StateClass string
	FromNet, Exists               bool
	Groups                        []itDelGroup
	Foreign, Hidden               int // Vorgänge anderer Abteilungen: beim Prüfen bzw. im Protokoll
	Times, Files                  int
	Duration                      string
}

type itDelSum struct {
	Assets, Ready, Deleted, Archived, Kept, Times, Files int
	Duration                                             string
}

// ITDeletionData: Übersicht, Fortschritt und Ergebnis eines Auftrags.
type ITDeletionData struct {
	BaseData
	D            itDelHead
	Assets       []itDelAssetView
	Hidden       int // Geräte anderer Abteilungen
	Sum          itDelSum
	Open         bool // die eigene, gültige Übersicht: bestätigen möglich
	Expired      bool
	NeedPassword bool
	LoginHint    string
	MarkDate     string
	Rest         []string // stehen gebliebene Geräte für „Rest neu prüfen“
	Reason, Err  string
	Backup       bool // vor dem Löschen läuft eine Sicherung
}

// itDelMay: Bereichsadministrator IT, irgendwo.
func (h *Handler) itDelMay(r *http.Request) bool { return h.itNetCan(r, itNetPermAdmin, "") }

const itDelHeadCols = `d.id::text, d.state, d.origin, d.mode, d.filter, COALESCE(d.user_id::text, ''), d.user_name, d.reason, d.backup_name, d.message, d.skipped, d.created_at, d.expires_at, d.finished_at`

func scanITDelHead(row pgx.Row, lang string, more ...any) (d itDelHead, err error) {
	err = row.Scan(append([]any{&d.ID, &d.State, &d.Origin, &d.Mode, &d.Filter, &d.UserID, &d.UserName, &d.Reason, &d.Backup, &d.Message, &d.Skipped, &d.Created, &d.Expires, &d.Finished}, more...)...)
	s := itDelStates[d.State]
	d.StateLabel, d.StateClass = tr(lang, s[0]), s[1]
	d.Message, d.At = tr(lang, d.Message), d.Created.In(workLocation).Format("02.01.2006 15:04")
	return d, err
}

// itDelLoad liest einen Auftrag. Namen, Titel und Zahlen gibt es nur für Geräte und Vorgänge in Abteilungen, für die die Person
// Bereichsadministrator IT ist; alles andere wird nur gezählt.
func (h *Handler) itDelLoad(r *http.Request, id string) (*ITDeletionData, error) {
	ctx, u, lang := r.Context(), getUser(r), h.requestLang(r)
	d := &ITDeletionData{}
	var err error
	if d.D, err = scanITDelHead(h.db.QueryRow(ctx, `SELECT `+itDelHeadCols+` FROM it_deletions d WHERE d.id = $1::uuid`, id), lang); err != nil {
		return nil, err
	}
	d.Reason = d.D.Reason
	may := func(depts []string) bool { return h.hasPermIn(r, itNetPermAdmin, depts) }
	rows, err := h.db.Query(ctx, `SELECT a.id::text, a.asset_id::text, a.name, a.serial_no, a.from_net, a.department_ids::text[], a.state, `+itDelAssetNow+`, a.why,
		a.foreign_count, a.times, a.minutes, a.files, EXISTS (SELECT 1 FROM it_assets x WHERE x.id = a.asset_id)
		FROM it_deletion_assets a JOIN it_deletions d ON d.id = a.deletion_id WHERE a.deletion_id = $1::uuid ORDER BY a.position`, id)
	if err != nil {
		return nil, err
	}
	type key struct{ row, outcome string }
	after := d.D.State != "vorschau" && d.D.State != "vorgemerkt" // danach zählt nur, was wirklich erledigt ist
	at, minutes, groups := map[string]int{}, map[string]int{}, map[key][]itDelItemView{}
	var states []string
	type line struct {
		a        itDelAssetView
		row, now string
		depts    []string
		min      int
	}
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (l line, err error) { // erst lesen, dann prüfen: Rechte fragen selbst nach
		err = row.Scan(&l.row, &l.a.ID, &l.a.Name, &l.a.Serial, &l.a.FromNet, &l.depts, &l.a.State, &l.now, &l.a.Why, &l.a.Foreign, &l.a.Times, &l.min, &l.a.Files, &l.a.Exists)
		return l, err
	})
	if err != nil {
		return nil, err
	}
	today := h.itDelToday(r)
	for _, l := range lines {
		a, row, min := l.a, l.row, l.min
		d.D.Total++
		if a.State == "geloescht" {
			d.D.Done++
		}
		if !may(l.depts) {
			d.Hidden++
			continue
		}
		a.State = today.state(a.ID, a.State, l.now)
		states = append(states, a.State)
		s := itDelAssetStates[a.State]
		a.StateLabel, a.StateClass, a.Why, a.Note = tr(lang, s[0]), s[1], tr(lang, a.Why), tr(lang, itDelNotes[a.State])
		if after && a.State != "geloescht" || a.Note != "" { // was direkt am Gerät hängt, geht erst mit dem Gerät
			a.Times, a.Files, min = 0, 0, 0
		}
		minutes[row] = min
		at[row] = len(d.Assets)
		d.Assets = append(d.Assets, a)
	}
	d.D.settle(lang, states)
	rows, err = h.db.Query(ctx, `SELECT i.deletion_asset_id::text, i.kind, i.number, i.title, i.department_ids::text[], i.outcome, i.why, i.times, i.minutes, i.files, i.done
		FROM it_deletion_items i JOIN it_deletion_assets a ON a.id = i.deletion_asset_id WHERE a.deletion_id = $1::uuid ORDER BY i.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var row, outcome string
		var v itDelItemView
		var depts []string
		var times, min, files int
		var done bool
		if err := rows.Scan(&row, &v.Kind, &v.Number, &v.Title, &depts, &outcome, &v.Why, &times, &min, &files, &done); err != nil {
			return nil, err
		}
		i, ok := at[row]
		if !ok {
			continue
		}
		a := &d.Assets[i]
		if a.Note != "" {
			continue // die Vorschau von damals gilt nicht mehr
		}
		if !may(depts) {
			a.Hidden++
			continue
		}
		v.Kind, v.Why = tr(lang, itDelKinds[v.Kind]), tr(lang, itdelete.ReasonText(v.Why))
		if outcome == itdelete.Delete {
			v.Files = files
		}
		if after && !done {
			groups[key{row, "rest"}] = append(groups[key{row, "rest"}], v)
			continue
		}
		groups[key{row, outcome}] = append(groups[key{row, outcome}], v)
		if after || a.Why == "" {
			switch outcome {
			case itdelete.Delete:
				d.Sum.Deleted++
			case itdelete.Archive:
				d.Sum.Archived++
			case itdelete.Keep:
				d.Sum.Kept++
			}
		}
		if outcome == itdelete.Delete {
			a.Times += times
			a.Files += files
			minutes[row] += min
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	labels := [][2]string{{itdelete.Blocked, "Verhindert das Löschen"}, {itdelete.Delete, "Wird gelöscht"}, {itdelete.Archive, "Wird abgeschlossen und archiviert"}, {itdelete.Keep, "Bleibt, nur das IT-Asset wird gelöst"}}
	if after {
		labels = [][2]string{{itdelete.Delete, "Gelöscht"}, {itdelete.Archive, "Abgeschlossen und archiviert"}, {itdelete.Keep, "Geblieben, vom IT-Asset gelöst"}, {"rest", "Nicht bearbeitet"}}
	}
	total := 0
	for row, i := range at {
		a := &d.Assets[i]
		for _, g := range labels {
			if list := groups[key{row, g[0]}]; len(list) > 0 {
				a.Groups = append(a.Groups, itDelGroup{Label: tr(lang, g[1]), Items: list})
			}
		}
		a.Duration = workDuration(minutes[row])
		if a.Why == "" && a.Note == "" && (!after || a.State == "geloescht") {
			d.Sum.Ready++
		}
		if after || a.Why == "" { // danach auch, was an einem stehen gebliebenen Gerät schon erledigt ist
			d.Sum.Times += a.Times
			d.Sum.Files += a.Files
			total += minutes[row]
		}
		if a.Exists && a.State != "geloescht" && a.State != "vorgemerkt" && a.Note == "" {
			d.Rest = append(d.Rest, a.ID)
		}
	}
	d.Sum.Assets, d.Sum.Duration = d.D.Total, workDuration(total)
	own := d.D.UserID == u.ID
	if !own && len(d.Assets) == 0 {
		return nil, pgx.ErrNoRows
	}
	d.Expired = d.D.State == "vorschau" && !d.D.Expires.After(time.Now())
	d.Open = own && d.D.State == "vorschau" && !d.Expired
	d.Backup = d.D.Mode == "alle" || d.D.Total >= itDelBackupFrom
	if d.Open {
		d.MarkDate = itDelDue(time.Now()).Format("02.01.2006")
		d.NeedPassword, d.LoginHint = h.itDelConfirmWay(r, u)
		d.LoginHint = tr(lang, d.LoginHint)
	}
	return d, nil
}

// itDelConfirmWay: bestätigt die Person mit Kennwort, oder genügt die frische Anmeldung? hint = weder noch.
func (h *Handler) itDelConfirmWay(r *http.Request, u *users.User) (password bool, hint string) {
	if due, _ := h.passwordChangeDue(r, u); due {
		return false, "Dein Kennwort muss erst gewechselt werden – bitte neu anmelden und ein neues vergeben."
	}
	if ok, _ := externalAllows(u, false); ok && u.PasswordHash != "" && !h.ssoPasswordDenied(r.Context(), u, itDelMethod) {
		return true, ""
	}
	if h.freshLogin(r, u) {
		return false, ""
	}
	return false, "Für deine Anmeldung gilt kein Kennwort. Bitte neu anmelden und innerhalb von 10 Minuten bestätigen."
}

// itDelMethod: Verfahren im Anmeldeprotokoll und in ssoPasswordRules.
const itDelMethod = "it-loeschung"

// ITDeletionPage: GET /it/loeschungen/{did}.
func (h *Handler) ITDeletionPage(w http.ResponseWriter, r *http.Request) {
	h.itDelShow(w, r, "", "", 0)
}

func (h *Handler) itDelShow(w http.ResponseWriter, r *http.Request, errMsg, reason string, status int) {
	id := chi.URLParam(r, "did")
	if !h.itDelMay(r) {
		http.Error(w, errITDelDenied.Error(), http.StatusForbidden)
		return
	}
	if !bareUUIDRe.MatchString(id) {
		http.NotFound(w, r)
		return
	}
	if !h.Mirror().On {
		if err := h.itDelStale(r.Context()); err != nil {
			itNetLog().Error().Err(err).Msg("it-assets löschen: stand")
		}
	}
	d, err := h.itDelLoad(r, id)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		itNetLog().Error().Err(err).Msg("it-assets löschen: übersicht")
		http.Error(w, plainErr(err), http.StatusInternalServerError)
		return
	}
	d.BaseData = h.baseData(r, itDelDetailPage, "IT-Assets löschen", "IT-Infrastruktur")
	d.Err = tr(d.Lang, errMsg)
	if errMsg != "" {
		d.Reason = reason
	}
	h.itDelFrame(&d.BaseData)
	if status != 0 {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
	}
	h.render(w, "it_deletion", d)
}

func (h *Handler) itDelFrame(b *BaseData) {
	l := func(s string) string { return tr(b.Lang, s) }
	attachAreaFrame(b, &areaFrame{Key: "it", Acts: pageActs{Std: defaultStd(b, tplListe), Band: []ribbonGroup{{Label: l("IT"), Items: []ribbonItem{
		{Key: "it-list", Label: l("IT-Assets"), Icon: "ti-server-2", Href: "/it"},
		{Key: "it-deletions", Label: l("Löschungen"), Icon: "ti-trash-x", Href: itDelURL, Tip: l("Vorgemerkte IT-Assets und Protokoll der Löschungen")},
	}}}}})
}

// ITDeleteWeb: POST /it/{id}/delete-web (Menüband „Löschen“) – öffnet die Übersicht, gelöscht wird erst dort.
func (h *Handler) ITDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || !h.isAreaAdmin(r, "it_asset", id) {
		refuseText(w, r, http.StatusForbidden, errITDelDenied.Error())
		return
	}
	h.itDelOpen(w, r, itDelRequest{Origin: "sofort", Mode: "einzeln", IDs: []string{id}})
}

// ITDeletionNewWeb: POST /it/loeschungen – Übersicht für angekreuzte (ids) oder alle gefilterten Geräte (all=1 mit type und net).
func (h *Handler) ITDeletionNewWeb(w http.ResponseWriter, r *http.Request) {
	if !h.itDelMay(r) || r.ParseForm() != nil {
		refuseText(w, r, http.StatusForbidden, errITDelDenied.Error())
		return
	}
	q := itDelRequest{Origin: "sofort", Mode: "auswahl"}
	if r.PostForm.Get("all") == "1" {
		q.Mode = "alle"
		typ, net := r.PostForm.Get("type"), r.PostForm.Get("net")
		all, err := h.it.List(r.Context(), "", "")
		if err != nil {
			itNetLog().Error().Err(err).Msg("it-assets löschen: liste")
			refuseText(w, r, http.StatusInternalServerError, plainErr(err))
			return
		}
		for _, a := range itFiltered(all, h.itVisibleIDs(r), typ, net) {
			q.IDs = append(q.IDs, a.ID)
		}
		var parts []string
		if typ != "" {
			_, byKey := h.itCategories(r.Context())
			label, _ := itCategoryLabelIcon(byKey, typ)
			parts = append(parts, label)
		}
		if net == "offline" {
			parts = append(parts, "nur offline")
		}
		q.Filter = strings.Join(parts, ", ")
	} else {
		for _, id := range r.PostForm["ids"] {
			if id = strings.ToLower(id); bareUUIDRe.MatchString(id) && !slices.Contains(q.IDs, id) {
				q.IDs = append(q.IDs, id)
			}
		}
		// „Neu prüfen“: Aus „alle gefilterten“ wird keine einfache Auswahl – Anzahl eintippen und Sicherung bleiben.
		if from := r.PostForm.Get("from"); bareUUIDRe.MatchString(from) {
			old, err := h.itDelLoad(r, from)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				itNetLog().Error().Err(err).Msg("it-assets löschen: alter auftrag")
				refuseText(w, r, http.StatusInternalServerError, plainErr(err))
				return
			}
			if err == nil && old.D.Mode == "alle" {
				q.Mode, q.Filter = old.D.Mode, old.D.Filter
			}
		}
	}
	h.itDelOpen(w, r, q)
}

func (h *Handler) itDelOpen(w http.ResponseWriter, r *http.Request, q itDelRequest) {
	lang := h.requestLang(r)
	switch n := len(q.IDs); {
	case h.Mirror().On || h.MaintLocked():
		refuseText(w, r, http.StatusConflict, tr(lang, "Gerade ist kein Löschen möglich (Wartungssperre oder nicht der aktive Server)."))
		return
	case n == 0:
		refuseText(w, r, http.StatusConflict, tr(lang, "Bitte mindestens ein IT-Asset auswählen."))
		return
	case n > itDelMaxAssets:
		refuseText(w, r, http.StatusConflict, tr(lang, "Höchstens %d IT-Assets auf einmal. Bitte den Filter enger wählen.", itDelMaxAssets))
		return
	}
	id, err := h.itDelPreview(r, q)
	switch {
	case errors.Is(err, errITDelDenied):
		refuseText(w, r, http.StatusForbidden, tr(lang, err.Error()))
	case err != nil:
		itNetLog().Error().Err(err).Msg("it-assets löschen: übersicht anlegen")
		refuseText(w, r, http.StatusInternalServerError, plainErr(err))
	default:
		http.Redirect(w, r, itDelURL+"/"+id, http.StatusSeeOther)
	}
}

// ITDeletionStartWeb: POST /it/loeschungen/{did}/start – jetzt löschen.
func (h *Handler) ITDeletionStartWeb(w http.ResponseWriter, r *http.Request) {
	h.itDelConfirm(w, r, func(id, reason string) error {
		u := getUser(r)
		if err := h.itDelClaim(r.Context(), id, u.ID, reason); err != nil {
			return err
		}
		go h.itDelRun(context.WithoutCancel(r.Context()), id, itDelActor{uid: u.ID, role: string(u.Role), fp: adminFPOf(r)}, nil)
		return nil
	})
}

// ITDeletionMarkWeb: POST /it/loeschungen/{did}/mark – in 30 Tagen löschen (it_deletion_marks.go).
func (h *Handler) ITDeletionMarkWeb(w http.ResponseWriter, r *http.Request) {
	h.itDelConfirm(w, r, func(id, reason string) error { return h.itDelMark(r, id, reason, time.Now()) })
}

// itDelConfirm prüft Grund, Anzahl und Kennwort. Ist der Auftrag schon gestartet (zweites Absenden, Zurück-Taste), zeigt die Seite
// seinen Stand.
func (h *Handler) itDelConfirm(w http.ResponseWriter, r *http.Request, do func(id, reason string) error) {
	id, u := chi.URLParam(r, "did"), getUser(r)
	if foreignOrigin(r, h.mailConfig().PublicURL) || h.mcpDeleteSessionBlock(r) || !h.itDelMay(r) || !bareUUIDRe.MatchString(id) {
		refuseText(w, r, http.StatusForbidden, errITDelDenied.Error())
		return
	}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	var mode string
	var total int
	err := h.db.QueryRow(r.Context(), `SELECT d.mode, (SELECT count(*) FROM it_deletion_assets a WHERE a.deletion_id = d.id) FROM it_deletions d
		WHERE d.id = $1::uuid AND d.user_id = $2::uuid AND d.state = 'vorschau' AND d.expires_at > now()`, id, u.ID).Scan(&mode, &total)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Redirect(w, r, itDelURL+"/"+id, http.StatusSeeOther)
		return
	}
	bad := func(msg string) { h.itDelShow(w, r, msg, reason, http.StatusUnprocessableEntity) }
	if err != nil {
		itNetLog().Error().Err(err).Msg("it-assets löschen: bestätigen")
		bad(plainErr(err))
		return
	}
	switch n := utf8.RuneCountInString(reason); {
	case n == 0:
		bad("Bitte einen Grund angeben.")
		return
	case n > itDelReasonMax:
		bad("Der Grund ist zu lang (höchstens 300 Zeichen).")
		return
	}
	if mode == "alle" {
		if n, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("count"))); err != nil || n != total {
			bad("Die eingetippte Anzahl stimmt nicht mit der Zahl der IT-Assets überein.")
			return
		}
	}
	switch password, hint := h.itDelConfirmWay(r, u); {
	case hint != "":
		bad(hint)
		return
	case password:
		if out := h.checkPersonPassword(r, u, r.PostFormValue("password"), "it-loeschung", nil); !out.OK { // = itDelMethod (Wächter liest die Zeichenkette)
			switch out.Kind {
			case authWait, authDown:
				bad(out.Text(h.requestLang(r)))
			default:
				bad("Das Kennwort stimmt nicht.")
			}
			return
		}
	}
	switch err := do(id, reason); {
	case errors.Is(err, errITDelBusy), errors.Is(err, errITDelNoMark):
		h.itDelShow(w, r, err.Error(), reason, http.StatusConflict)
	case err != nil && !errors.Is(err, errITDelUsed):
		itNetLog().Error().Err(err).Msg("it-assets löschen: starten")
		bad(plainErr(err))
	default: // auch „schon gestartet“: die Seite zeigt den Stand
		http.Redirect(w, r, itDelURL+"/"+id, http.StatusSeeOther)
	}
}

// ITDeletionStopWeb: POST /it/loeschungen/{did}/stop – hält nach dem laufenden Vorgang an.
func (h *Handler) ITDeletionStopWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "did")
	if !h.itDelMay(r) || !bareUUIDRe.MatchString(id) {
		refuseText(w, r, http.StatusForbidden, errITDelDenied.Error())
		return
	}
	d, err := h.itDelLoad(r, id) // nur wer den Auftrag sieht
	if err == nil && d.D.State == "laeuft" {
		_, err = h.db.Exec(r.Context(), `UPDATE it_deletions SET stop_requested = true WHERE id = $1::uuid AND state = 'laeuft'`, id)
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		itNetLog().Error().Err(err).Msg("it-assets löschen: anhalten")
	}
	http.Redirect(w, r, itDelURL+"/"+id, http.StatusSeeOther)
}

// ── Liste: vorgemerkt und Protokoll ──────────────────────────

// ITDeletionsData: Seite „IT: Löschungen“.
type ITDeletionsData struct {
	BaseData
	Marks []itDelMarkView
	Rows  []itDelHead
	Err   string
}

// ITDeletionsPage: GET /it/loeschungen.
func (h *Handler) ITDeletionsPage(w http.ResponseWriter, r *http.Request) {
	if !h.itDelMay(r) {
		http.Error(w, errITDelDenied.Error(), http.StatusForbidden)
		return
	}
	d := ITDeletionsData{BaseData: h.baseData(r, itDelListPage, "IT: Löschungen", "IT-Infrastruktur")}
	fail := func(err error) {
		itNetLog().Error().Err(err).Msg("it-assets löschen: liste")
		d.Err = h.errText(r, err)
	}
	if !h.Mirror().On {
		if err := h.itDelStale(r.Context()); err != nil {
			fail(err)
		}
	}
	var err error
	if d.Marks, err = h.itDelMarks(r); err != nil {
		fail(err)
	}
	if d.Rows, err = h.itDelLog(r, 100); err != nil {
		fail(err)
	}
	h.itDelFrame(&d.BaseData)
	h.render(w, "it_deletions", d)
}

// itDelLog: die letzten Aufträge mit mindestens einem Gerät im Recht der Person. Übersichten ohne Start sind kein Protokoll.
func (h *Handler) itDelLog(r *http.Request, limit int) ([]itDelHead, error) {
	rows, err := h.db.Query(r.Context(), `SELECT `+itDelHeadCols+`,
			ARRAY(SELECT a.asset_id || ' ' || a.state || ' ' || `+itDelAssetNow+` || ' ' || array_to_string(a.department_ids, ',') FROM it_deletion_assets a WHERE a.deletion_id = d.id)
		FROM it_deletions d WHERE d.state <> 'vorschau' ORDER BY d.created_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	lang := h.requestLang(r)
	type order struct {
		head   itDelHead
		assets []string
	}
	orders, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (o order, err error) { // erst lesen, dann prüfen: Rechte fragen selbst nach
		o.head, err = scanITDelHead(row, lang, &o.assets)
		return o, err
	})
	if err != nil {
		return nil, err
	}
	today := h.itDelToday(r)
	known := map[string]bool{} // je Abteilungsliste einmal fragen
	var out []itDelHead
	for _, o := range orders {
		if len(out) >= limit {
			break
		}
		d := o.head
		var states []string
		for _, a := range o.assets {
			f := strings.SplitN(a, " ", 4) // Gerät, Zustand damals, Zustand heute, Abteilungen
			depts := f[3]
			may, ok := known[depts]
			if !ok {
				var list []string
				if depts != "" {
					list = strings.Split(depts, ",")
				}
				may = h.hasPermIn(r, itNetPermAdmin, list)
				known[depts] = may
			}
			if may {
				d.Total++
				state := today.state(f[0], f[1], f[2])
				states = append(states, state)
				if state == "geloescht" {
					d.Done++
				}
			}
		}
		if d.Total > 0 {
			d.settle(lang, states)
			out = append(out, d)
		}
	}
	return out, nil
}

// itFiltered: die Geräte der Liste mit Filter – dieselbe Auswahl zeigt die Seite und nimmt „Alle gefilterten“.
func itFiltered(all []*it.Asset, visible map[string]bool, typ, net string) []*it.Asset {
	var out []*it.Asset
	for _, a := range all {
		if visible != nil && !visible[a.ID] || typ != "" && string(a.Type) != typ {
			continue
		}
		if net == "offline" && (a.NetSource == "" || a.NetDetached || a.NetState != "offline") {
			continue
		}
		out = append(out, a)
	}
	return out
}
