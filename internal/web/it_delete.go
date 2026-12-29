package web

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/itdelete"
	"pdh/internal/core/timecheck"
	"pdh/internal/core/users"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/it/netsync"
)

// IT-Asset endgültig löschen: der letzte Schritt, nachdem seine Vorgänge aufgelöst sind (core/itdelete, it_deletion.go).
// Steht noch ein Vorgang am Gerät – etwa einer, der gerade erst dazugekommen ist –, bleibt es stehen: Die Fremdschlüssel
// stehen auf SET NULL, die Datenbank selbst würde nicht warnen.

// itDeleteRef: eine Tabelle, die auf das Gerät zeigen kann. cond nennt die Spalten mit $1.
type itDeleteRef struct {
	table, label, cond string
	mode               itDeleteMode
}

type itDeleteMode int

const (
	itDelBlock itDeleteMode = iota // verhindert das Löschen
	itDelTime                      // läuft sie noch, bleibt das Gerät; sonst bleibt die Zeile, Zeiten mit Vermerk
	itDelDrop                      // gehört zum Gerät und geht mit
	itDelKeep                      // Nachweis: bleibt, auch ohne Gerät
	itDelMark                      // räumt die Datenbank ab (ON DELETE CASCADE)
)

// itDeleteRefs: Die Kennungen sind überall eindeutig (UUID), deshalb zählt jede Zeile mit dieser Kennung, gleich unter
// welcher Art („it“, „it_asset“) sie gespeichert ist.
var itDeleteRefs = []itDeleteRef{
	{"tickets", "Tickets", "it_asset_id = $1::uuid", itDelBlock},
	{"faults", "Störungen", "it_asset_id = $1::uuid", itDelBlock},
	{"tasks", "Aufgaben", "it_asset_id = $1::uuid", itDelBlock},
	{"maintenance_tasks", "Wartungen", "it_asset_id = $1::uuid", itDelBlock},
	{"time_entries", "Zeitbuchungen", "(it_asset_id = $1::uuid OR ref_id = $1::uuid)", itDelTime},
	{"work_sessions", "laufende Arbeiten", "(it_asset_id = $1::uuid OR ref_id = $1::uuid)", itDelTime},
	{"attachments", "Dateien", "ref_id = $1::uuid", itDelDrop},
	{"document_uses", "Dokumente", "ref_id = $1::uuid", itDelKeep},
	{"form_instances", "Formulare", "ref_id = $1::uuid", itDelKeep}, // Entwürfe gehen mit (itDeleteTx)
	{"protocol_entries", "Protokolleinträge", "ref_id = $1::uuid", itDelKeep},
	{"protocol_records", "Protokolle", "ref_id = $1::uuid", itDelKeep},
	{"stock_consumption", "Materialverbrauch", "ref_id = $1::uuid", itDelBlock},
	{"spare_part_reservations", "Reservierungen", "ref_id = $1::uuid", itDelBlock},
	{"part_bom_uses", "Ersatzteile", "ref_id = $1::uuid", itDelDrop},
	{"record_external_parties", "externe Beteiligte", "ref_id = $1::uuid", itDelDrop},
	{"asset_links", "Verknüpfungen", "(from_id = $1::uuid OR to_id = $1::uuid)", itDelDrop},
	{"sync_links", "Verknüpfungen mit Fremdsystemen", "ref_id = $1::uuid", itDelBlock},
	{"it_deletion_marks", "Vormerkung zum Löschen", "asset_id = $1::uuid", itDelMark},
}

// itDeleteRunning: Zeilen der Zeittabellen, an denen noch jemand arbeitet.
var itDeleteRunning = map[string]string{"time_entries": "ended_at IS NULL", "work_sessions": "time_entry_id IS NULL"}

// itDeleteOwned: Angaben, die zum Gerät selbst gehören und mit ihm verschwinden. Anschlüsse,
// Alarmstand und Zuständige räumt die Datenbank selbst ab.
var itDeleteOwned = []string{"record_categories", "record_field_values", "record_field_sets"}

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

type itDeleteQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// itDeleteHold: was außer den Vorgängen das Löschen des Geräts verhindert (nil = nichts). Liest nur.
func itDeleteHold(ctx context.Context, q itDeleteQuerier, id string) (*itdelete.Stay, error) {
	var found []string
	for _, ref := range itDeleteRefs {
		cond := ref.cond
		switch run := itDeleteRunning[ref.table]; {
		case ref.mode == itDelTime:
			cond += " AND " + run
		case ref.mode != itDelBlock || slices.Contains(itdelete.Tables(), ref.table):
			continue
		}
		var hit bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+ref.table+` WHERE `+cond+`)`, id).Scan(&hit); err != nil {
			return nil, err
		}
		if hit && ref.mode == itDelTime {
			return &itdelete.Stay{Msg: itdelete.ReasonText(itdelete.WhyRunning), Later: true}, nil
		}
		if hit {
			found = append(found, ref.label)
		}
	}
	if len(found) > 0 {
		return &itdelete.Stay{Msg: "Am Gerät hängt noch: " + strings.Join(found, ", ")}, nil
	}
	return nil, nil
}

// itDeleteTx prüft und löscht in einer Transaktion. checked ist der Stand, mit dem das Recht geprüft wurde: Unter
// der Sperre muss er noch gelten (die Anlage kann gewechselt haben), ebenso stand (itdelete.AssetStand: Dateien, direkte Zeiten). Das Recht selbst wird hier nicht noch einmal
// gefragt – das bräuchte eine zweite Verbindung aus dem Pool, während die Sperren stehen. before läuft unter den
// Sperren vor allem anderen (läuft der Auftrag noch, gilt die Vormerkung noch?). *itdelete.Stay = das Gerät bleibt.
func itDeleteTx(ctx context.Context, tx pgx.Tx, id string, actor *users.User, checked itDeleteScope, stand string, before func(context.Context, pgx.Tx) error) (attachments.Removed, error) {
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.user_id', $1, true), set_config('lock_timeout', '3s', true)`, actor.ID); err != nil {
		return nil, err
	}
	// Verweise ohne Fremdschlüssel sichert nur die Tabellensperre.
	lock := []string{"infrastructure_comments"}
	for _, ref := range itDeleteRefs {
		if ref.mode != itDelTime && ref.mode != itDelMark && ref.table != "attachments" && !slices.Contains(itdelete.Tables(), ref.table) {
			lock = append(lock, ref.table)
		}
	}
	if _, err := itdelete.Lock(ctx, tx, `it_asset_id = $1::uuid OR ref_id = $1::uuid`, id, id, lock...); err != nil {
		return nil, err
	}
	if before != nil {
		if err := before(ctx, tx); err != nil {
			return nil, err
		}
	}
	var name, source, ext, mac string
	if err := tx.QueryRow(ctx, `SELECT name, COALESCE(net_source, ''), COALESCE(net_external_id, ''), COALESCE(mac_address, '')
		FROM it_assets WHERE id = $1::uuid FOR UPDATE`, id).Scan(&name, &source, &ext, &mac); err != nil {
		return nil, err
	}
	depts, infra, err := recordScopeIn(ctx, tx, "it_asset", id)
	if err != nil {
		return nil, err
	}
	if !checked.same(itDeleteScope{depts, infra}) {
		return nil, errITDeleteMoved
	}
	if now, err := itdelete.AssetStand(ctx, tx, id); err != nil {
		return nil, err
	} else if now != stand {
		return nil, errITDeleteMoved
	}
	for _, table := range itdelete.Tables() { // der Fremdschlüssel hält neue ab, solange die Zeile gesperrt ist
		var left bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE it_asset_id = $1::uuid)`, id).Scan(&left); err != nil {
			return nil, err
		}
		if left {
			return nil, &itdelete.Stay{Msg: itdelete.MsgNew}
		}
	}
	if hold, err := itDeleteHold(ctx, tx, id); err != nil || hold != nil {
		if err == nil {
			err = hold
		}
		return nil, err
	}
	if _, err := timecheck.MarkGoneAsset(ctx, tx, id, timecheck.GoneAsset{Name: name, InfraID: infra}); err != nil {
		return nil, err
	}
	var removed attachments.Removed
	rows, err := tx.Query(ctx, `SELECT DISTINCT ref_type::text FROM attachments WHERE ref_id = $1::uuid`, id)
	if err != nil {
		return nil, err
	}
	kinds, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, ref := range kinds {
		list, err := attachments.DeleteRecordRows(ctx, tx, ref, id)
		if err != nil {
			return nil, err
		}
		removed = append(removed, list...)
	}
	for _, ref := range itDeleteRefs {
		if ref.mode != itDelDrop {
			continue
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+ref.table+` WHERE `+ref.cond, id); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM form_instances WHERE ref_id = $1::uuid AND state = 'draft'`, id); err != nil {
		return nil, err
	}
	for _, table := range itDeleteOwned {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE record_id = $1::uuid`, id); err != nil {
			return nil, err
		}
	}
	// Die Netzwerksuche legt es sonst beim nächsten Lauf wieder an.
	if err := netsync.Block(ctx, tx, source, ext, mac, name, actor.ID, ssoActorName(actor)); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM it_assets WHERE id = $1::uuid`, id); err != nil {
		return nil, err
	}
	return removed, writeHistory(ctx, tx, "it_asset", id, "deleted", "", name, "", "IT-Asset „"+name+"“ endgültig gelöscht", actor.ID)
}
