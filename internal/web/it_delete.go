package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/timecheck"
)

// IT-Asset endgültig löschen: nur der Bereichsadministrator IT (it.admin) und nur, wenn nichts mehr
// daran hängt. Alles andere bleibt auf „Außer Dienst“ – so verliert kein Vorgang sein Gerät (die
// Fremdschlüssel stehen auf SET NULL, die Datenbank selbst würde also nicht warnen).

// itDeleteRef: eine Tabelle, die auf das Gerät zeigen kann. cond nennt die Spalten mit $1.
type itDeleteRef struct{ table, label, cond string }

// itDeleteRefs: was das Löschen verhindert. Die Kennungen sind überall eindeutig (UUID), deshalb zählt
// jede Zeile mit dieser Kennung, gleich unter welcher Art („it“, „it_asset“) sie gespeichert ist.
var itDeleteRefs = []itDeleteRef{
	{"tickets", "Tickets", "it_asset_id = $1::uuid"},
	{"faults", "Störungen", "it_asset_id = $1::uuid"},
	{"tasks", "Aufgaben", "it_asset_id = $1::uuid"},
	{"maintenance_tasks", "Wartungen", "it_asset_id = $1::uuid"},
	{"time_entries", "Zeitbuchungen", "it_asset_id = $1::uuid OR ref_id = $1::uuid"},
	{"work_sessions", "laufende oder beendete Arbeiten", "it_asset_id = $1::uuid OR ref_id = $1::uuid"},
	{"attachments", "Dateien", "ref_id = $1::uuid"},
	{"document_uses", "Dokumente", "ref_id = $1::uuid"},
	{"form_instances", "Formulare", "ref_id = $1::uuid"},
	{"protocol_entries", "Protokolleinträge", "ref_id = $1::uuid"},
	{"protocol_records", "Protokolle", "ref_id = $1::uuid"},
	{"stock_consumption", "Materialverbrauch", "ref_id = $1::uuid"},
	{"spare_part_reservations", "Reservierungen", "ref_id = $1::uuid"},
	{"part_bom_uses", "Ersatzteile", "ref_id = $1::uuid"},
	{"record_external_parties", "externe Beteiligte", "ref_id = $1::uuid"},
	{"asset_links", "Verknüpfungen", "from_id = $1::uuid OR to_id = $1::uuid"},
	{"sync_links", "Verknüpfungen mit Fremdsystemen", "ref_id = $1::uuid"},
}

// itDeleteOwned: Angaben, die zum Gerät selbst gehören und mit ihm verschwinden. Anschlüsse,
// Alarmstand und Zuständige räumt die Datenbank selbst ab.
var itDeleteOwned = []string{"record_categories", "record_field_values", "record_field_sets"}

// itDeleteBlocked: am Gerät hängt noch etwas (Text für die Person).
type itDeleteBlocked struct{ refs []string }

func (e *itDeleteBlocked) Error() string {
	return "Das IT-Asset lässt sich nicht löschen. Daran hängt noch: " + strings.Join(e.refs, ", ") +
		". Setze es stattdessen auf „Außer Dienst“ – dann bleibt alles nachvollziehbar."
}

var errITDeleteMoved = errors.New("IT-Asset inzwischen geändert")

// itDeleteScope: wovon das Recht am Gerät abhängt (Anlage und Abteilungen).
type itDeleteScope struct {
	depts []string
	infra string
}

func (s itDeleteScope) same(o itDeleteScope) bool {
	a, b := slices.Clone(s.depts), slices.Clone(o.depts)
	slices.Sort(a)
	slices.Sort(b)
	return s.infra == o.infra && slices.Equal(a, b)
}

// itDeleteTx prüft und löscht in einer Transaktion. checked ist der Stand, mit dem das Recht geprüft wurde: Unter
// der Sperre muss er noch gelten (die Anlage kann gewechselt haben). Das Recht selbst wird hier nicht noch einmal
// gefragt – das bräuchte eine zweite Verbindung aus dem Pool, während die Sperren stehen.
func itDeleteTx(ctx context.Context, tx pgx.Tx, id, userID string, checked itDeleteScope) error {
	// Verweise ohne Fremdschlüssel sichert nur die Tabellensperre; bei den übrigen genügt die Zeilensperre.
	var lock []string
	for _, ref := range itDeleteRefs {
		if !strings.HasPrefix(ref.cond, "it_asset_id = $1::uuid") || strings.Contains(ref.cond, " OR ") {
			lock = append(lock, ref.table)
		}
	}
	if err := timecheck.LockForDelete(ctx, tx, strings.Join(lock, ", ")); err != nil {
		return err
	}
	var name string
	if err := tx.QueryRow(ctx, `SELECT name FROM it_assets WHERE id = $1::uuid FOR UPDATE`, id).Scan(&name); err != nil {
		return err
	}
	depts, infra, err := recordScopeIn(ctx, tx, "it_asset", id)
	if err != nil {
		return err
	}
	if !checked.same(itDeleteScope{depts, infra}) {
		return errITDeleteMoved
	}
	var found []string
	for _, ref := range itDeleteRefs {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+ref.table+` WHERE `+ref.cond, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			found = append(found, fmt.Sprintf("%s (%d)", ref.label, n))
		}
	}
	if len(found) > 0 {
		return &itDeleteBlocked{refs: found}
	}
	for _, table := range itDeleteOwned {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE record_id = $1::uuid`, id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM it_assets WHERE id = $1::uuid`, id); err != nil {
		return err
	}
	return writeHistory(ctx, tx, "it_asset", id, "deleted", "", name, "", "IT-Asset „"+name+"“ endgültig gelöscht", userID)
}

// ITDeleteWeb: POST /it/{id}/delete-web (Menüband „Löschen“). Erfolg führt zur Liste, eine Ablehnung
// kommt als Satz zurück, den das Menüband in der Statusleiste zeigt.
func (h *Handler) ITDeleteWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	var checked itDeleteScope
	may := bareUUIDRe.MatchString(id)
	if may { // erst den Stand lesen, dann das Recht prüfen
		var err error
		if checked.depts, checked.infra, err = h.recordScopeErr(ctx, "it_asset", id); err != nil {
			itNetLog().Error().Err(err).Msg("it-asset löschen")
			refuseText(w, r, http.StatusInternalServerError, plainErr(err))
			return
		}
		may = h.isAreaAdmin(r, "it_asset", id)
	}
	if !may {
		refuseText(w, r, http.StatusForbidden, "Keine Berechtigung: Endgültig löschen darf nur der Bereichsadministrator IT.")
		return
	}
	err := func() error {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := itDeleteTx(ctx, tx, id, getUser(r).ID, checked); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}()
	var blocked *itDeleteBlocked
	switch {
	case err == nil:
		http.Redirect(w, r, "/it", http.StatusSeeOther)
	case errors.As(err, &blocked):
		refuseText(w, r, http.StatusConflict, blocked.Error())
	case errors.Is(err, errITDeleteMoved):
		refuseText(w, r, http.StatusConflict, "Das IT-Asset wurde gerade geändert. Bitte die Seite neu laden und noch einmal versuchen.")
	case errors.Is(err, pgx.ErrNoRows):
		refuseText(w, r, http.StatusNotFound, "Das IT-Asset gibt es nicht mehr.")
	case timecheck.DeleteBusy(err):
		refuseText(w, r, http.StatusConflict, "Gerade wird an diesen Daten gearbeitet. Bitte gleich noch einmal versuchen.")
	default:
		itNetLog().Error().Err(err).Msg("it-asset löschen")
		refuseText(w, r, http.StatusInternalServerError, plainErr(err))
	}
}
