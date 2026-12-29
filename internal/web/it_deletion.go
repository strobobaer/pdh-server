package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"pdh/internal/core/itdelete"
	"pdh/internal/core/rbac"
	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
)

// IT-Assets samt Vorgängen löschen (Entwurf 2026-12-29-it-assets-loeschen): Übersicht, Auftrag und Lauf.
//
// Die Übersicht steht als Auftrag im Zustand „vorschau“ in it_deletions, mit einem Fingerabdruck je Gerät. Beim Lauf wird jedes
// Gerät neu geplant; weicht der Fingerabdruck ab, bleibt es stehen. Danach je Vorgang eine Transaktion (core/itdelete) und
// zuletzt das Gerät (itDeleteTx). Der Merker „erledigt“ steht in derselben Transaktion wie das Löschen – nach einem Abbruch
// stimmt das Protokoll. Ein abgebrochener Auftrag läuft nie von selbst weiter.
//
// Die handelnde Person steckt immer in einer Anfrage (r bzw. asUser mit withAdminActor): So gelten Abteilung, Stammabteilung,
// Anlagen im Bau und die Beschränkung ohne zweiten Faktor auch im Hintergrund.

const (
	itDelMaxAssets  = 500 // je Auftrag
	itDelBackupFrom = 10  // ab so vielen Geräten vorher sichern
	itDelMarkDays   = 30
	itDelURL        = "/it/loeschungen"
)

var (
	errITDelDenied = errors.New("Keine Berechtigung: Endgültig löschen darf nur der Bereichsadministrator IT.")
	errITDelBusy   = errors.New("Es läuft schon ein Auftrag. Bitte warten, bis er fertig ist.")
	errITDelUsed   = errors.New("Dieser Auftrag wurde schon gestartet oder ist abgelaufen. Bitte neu prüfen.")
)

const (
	itDelWhyChanged = "Seit der Übersicht geändert – bitte neu prüfen."
	itDelWhyForeign = "Daran hängen Vorgänge einer Abteilung, für die dir das Recht fehlt."
	itDelWhyDenied  = "Das Recht am Gerät fehlt."
	itDelWhyGone    = "Das Gerät gibt es nicht mehr."
)

// itDelPlan: was mit einem Gerät geschähe, gelesen mit den Rechten der Person.
type itDelPlan struct {
	Asset          itdelete.Asset
	Serial, MAC    string
	Status         string
	FromNet        bool
	Scope          itDeleteScope
	Items          []itDelItem // nur Vorgänge im Recht der Person
	Foreign        int         // Vorgänge außerhalb: nur die Zahl
	Times, Minutes int         // direkt auf das Gerät gebucht
	Files          int
	Stand          string // Inhalt des Geräts selbst (itdelete.AssetStand)
	Why            string // das Gerät bleibt ganz stehen
	Later          bool   // … aber nur vorübergehend
}

type itDelItem struct {
	itdelete.Record
	Scope itDeleteScope
}

// itDelPlanFor plant ein Gerät. errITDelDenied und pgx.ErrNoRows sind eigene Fälle.
func (h *Handler) itDelPlanFor(r *http.Request, id string) (*itDelPlan, error) {
	ctx := r.Context()
	p := &itDelPlan{Asset: itdelete.Asset{ID: id}}
	if err := h.db.QueryRow(ctx, `SELECT name, COALESCE(serial_no, ''), COALESCE(mac_address, ''), status::text, net_source IS NOT NULL
		FROM it_assets WHERE id = $1::uuid`, id).Scan(&p.Asset.Name, &p.Serial, &p.MAC, &p.Status, &p.FromNet); err != nil {
		return nil, err
	}
	var err error
	if p.Scope.depts, p.Scope.infra, err = h.recordScopeErr(ctx, "it_asset", id); err != nil { // erst den Stand, dann das Recht
		return nil, err
	}
	if !h.isAreaAdmin(r, "it_asset", id) {
		return nil, errITDelDenied
	}
	p.Asset.InfraID = p.Scope.infra
	recs, err := itdelete.Records(ctx, h.db, p.Asset)
	if err != nil {
		return nil, err
	}
	blocked := 0
	for _, rec := range recs {
		it := itDelItem{Record: rec}
		if it.Scope.depts, it.Scope.infra, err = h.recordScopeErr(ctx, rec.Kind, rec.ID); err != nil {
			return nil, err
		}
		if !h.hasPermRec(r, itNetPermAdmin, rec.Kind, rec.ID) {
			p.Foreign++
			continue
		}
		if rec.Outcome == itdelete.Blocked {
			blocked++
		}
		p.Items = append(p.Items, it)
	}
	if err := h.db.QueryRow(ctx, `SELECT count(*), COALESCE(sum(duration_min) FILTER (WHERE NOT pending), 0)::int FROM time_entries
		z
		WHERE `+itdelete.DirectTimes("z", "$1::uuid"), id).Scan(&p.Times, &p.Minutes); err != nil {
		return nil, err
	}
	if err := h.db.QueryRow(ctx, `SELECT count(*) FROM attachments WHERE ref_id = $1::uuid`, id).Scan(&p.Files); err != nil {
		return nil, err
	}
	if p.Stand, err = itdelete.AssetStand(ctx, h.db, id); err != nil {
		return nil, err
	}
	hold, err := itDeleteHold(ctx, h.db, id)
	if err != nil {
		return nil, err
	}
	switch {
	case p.Foreign > 0:
		p.Why = itDelWhyForeign
	case blocked > 0:
		p.Why, p.Later = itdelete.ReasonText(itdelete.WhyRunning), true
	case hold != nil:
		p.Why, p.Later = hold.Msg, hold.Later
	}
	return p, nil
}

// print: Fingerabdruck – alles, was die Person in der Übersicht bestätigt. Bei Vorgängen, die gelöscht oder archiviert werden, gehört
// ihr Inhalt dazu (Record.Stand: Text, Status, Kommentare, Dateien, Zeiten); was bleibt, darf sich weiter ändern.
func (p *itDelPlan) print() string {
	lines := make([]string, 0, len(p.Items))
	for _, it := range p.Items {
		d := slices.Sorted(slices.Values(it.Scope.depts))
		stand := it.Stand
		if it.Outcome == itdelete.Keep {
			stand = ""
		}
		lines = append(lines, fmt.Sprint(it.Kind, it.ID, it.Outcome, it.Why, stand, it.Times, it.Minutes, it.Files, it.Scope.infra, d))
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(fmt.Sprint(p.Asset.ID, p.Scope.infra, slices.Sorted(slices.Values(p.Scope.depts)), p.Foreign, p.Times, p.Minutes, p.Files, p.Stand, p.Why, "\n") + strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// itDelRequest: was eine Übersicht umfasst.
type itDelRequest struct {
	Origin, Mode, Filter, Reason string
	IDs                          []string
	Check                        func(p *itDelPlan) error // Tageslauf: stimmt die Planung noch mit der Bestätigung überein?
}

// itDelPreview plant die Geräte und legt die Übersicht an. Geräte ohne Recht werden nur gezählt.
func (h *Handler) itDelPreview(r *http.Request, q itDelRequest) (id string, err error) {
	ctx, u := r.Context(), getUser(r)
	var plans []*itDelPlan
	skipped := 0
	for _, aid := range q.IDs {
		p, err := h.itDelPlanFor(r, aid)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			continue
		case errors.Is(err, errITDelDenied):
			skipped++
			continue
		case err != nil:
			return "", err
		}
		if q.Check != nil {
			if err := q.Check(p); err != nil {
				return "", err
			}
		}
		plans = append(plans, p)
	}
	if len(plans) == 0 {
		return "", errITDelDenied
	}
	err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		// Alte Übersichten ohne Start sind kein Protokoll.
		if _, err := tx.Exec(ctx, `DELETE FROM it_deletions WHERE state = 'vorschau' AND expires_at < now() - interval '1 day'`); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO it_deletions (origin, mode, filter, skipped, reason, user_id, user_name)
			VALUES ($1, $2, $3, $4, $5, $6::uuid, $7) RETURNING id::text`, q.Origin, q.Mode, q.Filter, skipped, q.Reason, u.ID, ssoActorName(u)).Scan(&id); err != nil {
			return err
		}
		for i, p := range plans {
			var row string
			if err := tx.QueryRow(ctx, `INSERT INTO it_deletion_assets (deletion_id, position, asset_id, name, serial_no, mac, from_net, department_ids, fingerprint, why, foreign_count, times, minutes, files)
				VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6, $7, $8::uuid[], $9, $10, $11, $12, $13, $14) RETURNING id::text`,
				id, i+1, p.Asset.ID, p.Asset.Name, p.Serial, p.MAC, p.FromNet, nonNil(p.Scope.depts), p.print(), p.Why, p.Foreign, p.Times, p.Minutes, p.Files).Scan(&row); err != nil {
				return err
			}
			b := &pgx.Batch{}
			for _, it := range p.Items {
				b.Queue(`INSERT INTO it_deletion_items (deletion_asset_id, kind, ref_id, number, title, department_ids, outcome, why, times, minutes, files)
					VALUES ($1::uuid, $2, $3::uuid, $4, $5, $6::uuid[], $7, $8, $9, $10, $11)`,
					row, it.Kind, it.ID, it.Number, it.Title, nonNil(it.Scope.depts), it.Outcome, it.Why, it.Times, it.Minutes, it.Files)
			}
			if err := tx.SendBatch(ctx, b).Close(); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// ── Auftrag ──────────────────────────────────────────────────

// itDelLease: So lange gehört ein laufender Auftrag seinem Server, ohne dass er sich meldet; er meldet sich alle itDelBeat.
const (
	itDelLease = `interval '2 minutes'`
	itDelBeat  = 20 * time.Second
)

// itDelStale: Ein Auftrag „läuft“, dessen Server sich nicht mehr meldet, ist beim Neustart oder Rollentausch abgebrochen. Lebt der andere
// doch noch, hört er vor dem nächsten Vorgang auf (itDelHeld).
func (h *Handler) itDelStale(ctx context.Context) error {
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE it_deletions SET state = 'abgebrochen', finished_at = now(), message = 'Der Server wurde währenddessen neu gestartet oder hat sich nicht mehr gemeldet. Was erledigt war, bleibt erledigt.'
			WHERE state = 'laeuft' AND COALESCE(lease_until, '-infinity') < clock_timestamp() RETURNING id::text`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil || len(ids) == 0 {
			return err
		}
		return itDelSettle(ctx, tx, ids)
	})
}

type itDelExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// itDelSettle: Geräte, an denen schon etwas erledigt ist, stehen nach einem Abbruch auf „teilweise“.
func itDelSettle(ctx context.Context, q itDelExecer, ids []string) error {
	_, err := q.Exec(ctx, `UPDATE it_deletion_assets a SET state = 'teilweise', why = CASE WHEN why = '' THEN 'Angehalten – der Rest steht noch.' ELSE why END
		WHERE a.deletion_id = ANY($1::uuid[]) AND a.state = 'offen' AND EXISTS (SELECT 1 FROM it_deletion_items i WHERE i.deletion_asset_id = a.id AND i.done)`, ids)
	return err
}

// itDelClaim macht aus der eigenen, gültigen Übersicht den laufenden Auftrag – genau einmal.
func (h *Handler) itDelClaim(ctx context.Context, id, uid, reason string) error {
	h.itDelMu.Lock()
	defer h.itDelMu.Unlock()
	if h.itDelCurrent != "" {
		return errITDelBusy
	}
	if err := h.itDelStale(ctx); err != nil {
		return err
	}
	owner := uuid.NewString()
	tag, err := h.db.Exec(ctx, `UPDATE it_deletions SET state = 'laeuft', started_at = now(), reason = $3, owner = $4::uuid, lease_until = clock_timestamp() + `+itDelLease+`
		WHERE id = $1::uuid AND user_id = $2::uuid AND state = 'vorschau' AND expires_at > now()`, id, uid, reason, owner)
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &pg) && pg.Code == "23505":
		return errITDelBusy
	case err != nil:
		return err
	case tag.RowsAffected() == 0:
		return errITDelUsed
	}
	h.itDelCurrent, h.itDelOwner = id, owner
	return nil
}

// itDelHalt: Der Auftrag hält an, der Rest bleibt stehen.
type itDelHalt string

func (e itDelHalt) Error() string { return string(e) }

const itDelStopped = itDelHalt("Angehalten. Der Rest steht noch.")

// itDelHeld prüft in der Transaktion, die gleich löscht: Der Auftrag läuft noch, gehört diesem Lauf und soll nicht anhalten. Die Zeile
// bleibt bis zum Ende gesperrt – „Anhalten“ und ein anderer Server warten so lange.
func itDelHeld(ctx context.Context, tx pgx.Tx, id, owner string) error {
	var stop bool
	err := tx.QueryRow(ctx, `SELECT stop_requested FROM it_deletions WHERE id = $1::uuid AND state = 'laeuft' AND owner = $2::uuid FOR SHARE`, id, owner).Scan(&stop)
	if errors.Is(err, pgx.ErrNoRows) {
		return itDelHalt("Der Auftrag gehört nicht mehr diesem Server. Der Rest steht noch.")
	}
	if err == nil && stop {
		return itDelStopped
	}
	return err
}

// itDelKeepAlive meldet den Lauf, bis stop zu ist.
func (h *Handler) itDelKeepAlive(id, owner string, stop <-chan struct{}) {
	tick := time.NewTicker(itDelBeat)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			ctx, cancel := context.WithTimeout(context.Background(), itDelBeat)
			if _, err := h.db.Exec(ctx, `UPDATE it_deletions SET lease_until = clock_timestamp() + `+itDelLease+` WHERE id = $1::uuid AND owner = $2::uuid AND state = 'laeuft'`, id, owner); err != nil {
				itNetLog().Warn().Err(err).Str("auftrag", id).Msg("it-assets löschen: lebenszeichen")
			}
			cancel()
		}
	}
}

// itDelActor: wer handelt, und mit welcher Rolle bestätigt wurde. fp = Sitzung mit freigegebenen Abteilungen ("" = keine).
type itDelActor struct{ uid, role, fp string }

// request lädt die Person neu: nur mit aktivem Konto und derselben Rolle. Ohne zweiten Faktor bestätigt heißt auch ohne ihn
// gelaufen (die wirksame Rolle trägt die Marke).
func (h *Handler) itDelActing(ctx context.Context, a itDelActor) (*http.Request, error) {
	ctx = withAdminActor(ctx, a.uid, a.fp)
	u, err := h.loadPerson(ctx, a.uid)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (u == nil || !u.Active)) {
		return nil, errITDelDenied
	}
	if err != nil {
		return nil, err
	}
	if rbac.BaseRole(string(u.Role)) != rbac.BaseRole(a.role) {
		return nil, errITDelDenied
	}
	if rbac.IsLimited(a.role) {
		u.Role = users.Role(a.role)
	}
	return h.asUser(ctx, u), nil
}

// itDelAuto: Zusatz des Tageslaufs – unter den Sperren jeder Transaktion: Gilt die Vormerkung noch?
type itDelAuto func(ctx context.Context, tx pgx.Tx, assetID string) error

type itDelAsset struct {
	row, id, print string
	items          map[string]string // Kennung des Vorgangs → Zeile
	files          int
}

// So lange darf ein Auftrag samt Sicherung höchstens laufen; danach bleiben noch itDelRunGrace zum Aufhören. (Variablen für Tests.)
var itDelRunMax, itDelRunGrace = 6 * time.Hour, time.Minute

// itDelRun führt den Auftrag aus und schreibt das Ergebnis. Läuft unabhängig von der Anfrage. Panik und Hänger beenden nur den Auftrag:
// Danach ist er „fehlgeschlagen“ und der nächste kann starten. Wacht ein hängender Lauf doch noch auf, löscht er nichts mehr (itDelHeld).
func (h *Handler) itDelRun(ctx context.Context, id string, who itDelActor, auto itDelAuto) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), itDelRunMax)
	defer cancel()
	h.itDelMu.Lock()
	owner, alive := h.itDelOwner, make(chan struct{})
	h.itDelMu.Unlock()
	defer func() {
		close(alive)
		h.itDelMu.Lock()
		h.itDelCurrent, h.itDelOwner = "", ""
		h.itDelMu.Unlock()
	}()
	go h.itDelKeepAlive(id, owner, alive)
	type result struct{ state, msg string }
	done := make(chan result, 1)
	go func() {
		var r result
		if err := itDelGuard(func() error { r.state, r.msg = h.itDelWork(ctx, id, owner, who, auto); return nil }); err != nil {
			r = result{"fehlgeschlagen", err.Error()}
		}
		done <- r
	}()
	var res result
	select {
	case res = <-done:
	case <-ctx.Done():
		select {
		case res = <-done:
		case <-time.After(itDelRunGrace):
			res.state = "fehlgeschlagen"
		}
	}
	if ctx.Err() != nil && res.state != "fertig" {
		res = result{"fehlgeschlagen", "Der Auftrag hat zu lange gedauert und wurde beendet. Was erledigt war, bleibt erledigt."}
	}
	state, msg := res.state, res.msg
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer stop()
	err := pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE it_deletions SET state = $2, message = $3, finished_at = now() WHERE id = $1::uuid AND owner = $4::uuid AND state = 'laeuft'`, id, state, msg, owner)
		if err != nil || tag.RowsAffected() == 0 { // schon von einem anderen Server abgeschlossen
			return err
		}
		return itDelSettle(ctx, tx, []string{id})
	})
	if err != nil {
		itNetLog().Error().Err(err).Msg("it-assets löschen: abschluss")
	}
	itNetLog().Info().Str("auftrag", id).Str("user", who.uid).Str("ergebnis", state).Msg("it-assets löschen beendet")
}

func (h *Handler) itDelWork(ctx context.Context, id, owner string, who itDelActor, auto itDelAuto) (state, msg string) {
	fail := func(err error) (string, string) {
		itNetLog().Error().Err(err).Str("auftrag", id).Msg("it-assets löschen")
		return "fehlgeschlagen", plainErr(err)
	}
	var mode string
	if err := h.db.QueryRow(ctx, `SELECT mode FROM it_deletions WHERE id = $1::uuid`, id).Scan(&mode); err != nil {
		return fail(err)
	}
	list, files, err := h.itDelLoadWork(ctx, id)
	if err != nil {
		return fail(err)
	}
	if auto != nil || mode == "alle" || len(list) >= itDelBackupFrom {
		name, err := h.itDelBackup(ctx, who.uid, files > 0)
		if err != nil {
			itNetLog().Error().Err(err).Str("auftrag", id).Msg("it-assets löschen: sicherung")
			return "fehlgeschlagen", itDelBackupFailed + plainErr(err)
		}
		if _, err := h.db.Exec(ctx, `UPDATE it_deletions SET backup_name = $2 WHERE id = $1::uuid`, id, name); err != nil {
			return fail(err)
		}
	}
	for _, a := range list {
		if why := h.itDelStop(ctx, id); why != "" {
			return "abgebrochen", why
		}
		r, err := h.itDelActing(ctx, who)
		if errors.Is(err, errITDelDenied) {
			return "abgebrochen", "Konto oder Rolle der Person haben sich geändert. Der Rest steht noch."
		}
		if err != nil {
			return fail(err)
		}
		err = h.itDelOne(r, id, owner, a, who, auto)
		var halt itDelHalt
		if errors.As(err, &halt) {
			return "abgebrochen", string(halt)
		}
		if err != nil { // unerwarteter Fehler: nicht mit den übrigen Geräten weitermachen
			if serr := h.itDelStay(ctx, a.row, plainErr(err)); serr != nil {
				itNetLog().Error().Err(serr).Msg("it-assets löschen: protokoll")
			}
			return fail(err)
		}
	}
	return "fertig", ""
}

const itDelBackupFailed = "Sicherung fehlgeschlagen – es wurde nichts gelöscht: "

func (h *Handler) itDelLoadWork(ctx context.Context, id string) (list []*itDelAsset, files int, err error) {
	rows, err := h.db.Query(ctx, `SELECT a.id::text, a.asset_id::text, a.fingerprint, a.files,
			COALESCE((SELECT sum(i.files) FROM it_deletion_items i WHERE i.deletion_asset_id = a.id), 0)::int,
			ARRAY(SELECT i.ref_id::text || ' ' || i.id::text FROM it_deletion_items i WHERE i.deletion_asset_id = a.id)
		FROM it_deletion_assets a WHERE a.deletion_id = $1::uuid AND a.state = 'offen' ORDER BY a.position`, id)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		a := &itDelAsset{items: map[string]string{}}
		var more int
		var items []string
		if err := rows.Scan(&a.row, &a.id, &a.print, &a.files, &more, &items); err != nil {
			return nil, 0, err
		}
		for _, s := range items {
			ref, row, _ := strings.Cut(s, " ")
			a.items[ref] = row
		}
		files += a.files + more
		list = append(list, a)
	}
	return list, files, rows.Err()
}

// itDelBackup: Pflichtsicherung wie bei „Importe löschen“.
func (h *Handler) itDelBackup(ctx context.Context, uid string, uploads bool) (string, error) {
	if h.itDelBackupHook != nil {
		return h.itDelBackupHook(ctx, uid, uploads)
	}
	comps := []string{backupCompDatabase}
	if uploads {
		comps = append(comps, backupCompUploads)
	}
	backupMu.Lock()
	defer backupMu.Unlock()
	_, name, err := h.createBackup(ctx, comps, "it_delete", "", uid)
	return name, err
}

// itDelStop: warum der Lauf jetzt anhält ("" = weiter).
func (h *Handler) itDelStop(ctx context.Context, id string) string {
	if h.Mirror().On {
		return "Dieser Server ist nicht mehr der aktive. Der Rest steht noch."
	}
	if h.MaintLocked() {
		return "Wartungssperre – der Rest steht noch."
	}
	var stop bool
	if err := h.db.QueryRow(ctx, `SELECT stop_requested FROM it_deletions WHERE id = $1::uuid`, id).Scan(&stop); err != nil || stop {
		return string(itDelStopped)
	}
	return ""
}

func (h *Handler) itDelStay(ctx context.Context, row, why string) error {
	_, err := h.db.Exec(ctx, `UPDATE it_deletion_assets a SET why = $2,
		state = CASE WHEN EXISTS (SELECT 1 FROM it_deletion_items i WHERE i.deletion_asset_id = a.id AND i.done) THEN 'teilweise' ELSE 'bleibt' END
		WHERE a.id = $1::uuid`, row, why)
	return err
}

// itDelOne: ein Gerät. itDelHalt = der Auftrag hält hier an.
func (h *Handler) itDelOne(r *http.Request, id, owner string, a *itDelAsset, who itDelActor, auto itDelAuto) error {
	ctx, u := r.Context(), getUser(r)
	p, err := h.itDelPlanFor(r, a.id)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return h.itDelStay(ctx, a.row, itDelWhyGone)
	case errors.Is(err, errITDelDenied):
		return h.itDelStay(ctx, a.row, itDelWhyDenied)
	case err != nil:
		return err
	case p.Why != "":
		return h.itDelStay(ctx, a.row, p.Why)
	case p.print() != a.print:
		return h.itDelStay(ctx, a.row, itDelWhyChanged)
	}
	stay := func(err error) error { // Ablehnung ins Protokoll, alles andere nach oben
		var s *itdelete.Stay
		if errors.Is(err, errITDeleteMoved) {
			return h.itDelStay(ctx, a.row, itDelWhyChanged)
		}
		if err = itdelete.StayOf(err); errors.As(err, &s) {
			return h.itDelStay(ctx, a.row, s.Msg)
		}
		return err
	}
	// Vor jeder Transaktion: Hält der Auftrag an, und hat die Person noch die Rechte? (Unter den Sperren ginge das nur über eine
	// zweite Verbindung.) In der Transaktion dann: Gehört der Auftrag noch diesem Lauf, gilt die Vormerkung noch, sind Anlage und
	// Abteilungen des Geräts noch die geprüften?
	ready := func(kind, rec string) error {
		if why := h.itDelStop(ctx, id); why != "" {
			return itDelHalt(why)
		}
		r, err := h.itDelActing(ctx, who)
		if errors.Is(err, errITDelDenied) {
			return itDelHalt("Konto oder Rolle der Person haben sich geändert. Der Rest steht noch.")
		}
		if err != nil {
			return err
		}
		if !h.isAreaAdmin(r, "it_asset", a.id) || rec != "" && !h.hasPermRec(r, itNetPermAdmin, kind, rec) {
			return &itdelete.Stay{Msg: itDelWhyDenied}
		}
		return nil
	}
	held := func(ctx context.Context, tx pgx.Tx) error {
		if auto != nil {
			if err := auto(ctx, tx, a.id); err != nil {
				return err
			}
		}
		return itDelHeld(ctx, tx, id, owner)
	}
	plan := make([]itdelete.Record, len(p.Items))
	for i, it := range p.Items {
		plan[i] = it.Record
	}
	for _, it := range p.Items {
		if err := ready(it.Kind, it.ID); err != nil {
			return stay(err)
		}
		_, removed, err := itdelete.Resolve(ctx, h.db, p.Asset, it.Record, plan, u.ID, func(ctx context.Context, tx pgx.Tx, rec itdelete.Record) error {
			if err := held(ctx, tx); err != nil {
				return err
			}
			if depts, infra, err := recordScopeIn(ctx, tx, "it_asset", a.id); err != nil {
				return err
			} else if !p.Scope.same(itDeleteScope{depts, infra}) {
				return errITDeleteMoved
			}
			depts, infra, err := recordScopeIn(ctx, tx, rec.Kind, rec.ID)
			if err != nil {
				return err
			}
			if !it.Scope.same(itDeleteScope{depts, infra}) {
				return errITDeleteMoved
			}
			_, err = tx.Exec(ctx, `UPDATE it_deletion_items SET done = true WHERE id = $1::uuid`, a.items[rec.ID])
			return err
		})
		attachments.RemoveFiles(ctx, h.db, removed)
		if err != nil {
			return stay(err)
		}
	}
	for i := 1; ; i++ {
		if err := ready("", ""); err != nil {
			return stay(err)
		}
		var removed attachments.Removed
		err = pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
			var err error
			if removed, err = itDeleteTx(ctx, tx, a.id, u, p.Scope, p.Stand, held); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, `UPDATE it_deletion_assets SET state = 'geloescht', why = '' WHERE id = $1::uuid`, a.row)
			return err
		})
		if err == nil {
			attachments.RemoveFiles(ctx, h.db, removed)
			return nil
		}
		if i == 3 || !itdelete.Retry(err) {
			return stay(err)
		}
		time.Sleep(time.Duration(i) * 200 * time.Millisecond)
	}
}
