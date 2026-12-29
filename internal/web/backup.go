package web

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"pdh/internal/core/assignees"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"pdh"
	"pdh/internal/core/listsort"
	"pdh/internal/ha"
	"pdh/pkg/config"
	"pdh/pkg/database"
)

// Datensicherung & Wiederherstellung (Verwaltung -> Datensicherung).
//
// Eine Sicherung ist eine ZIP-Datei im Sicherungsordner (PDH_BACKUP_DIR,
// Standard ./backups) mit:
//   manifest.json          - Programmversion, Schema-Stand, Tabellen, Sequenzen
//   db/<tabelle>.csv       - jede Tabelle als CSV (COPY, konsistenter Schnappschuss)
//   files/uploads/...      - Anhaenge, Bilder, Handbuch-Bildschirmfotos
//   files/chat_files/...   - Chat-Dateien
// Die Wiederherstellung laeuft fuer die Datenbank in EINER Transaktion: bei
// jedem Fehler bleibt der alte Stand unveraendert. Vorher wird automatisch
// eine Sicherheitskopie des aktuellen Stands erstellt.

const (
	backupCompDatabase = "database"
	backupCompUploads  = "uploads"
	backupCompChat     = "chat_files"
)

type backupComponent struct {
	Key, Label, Hint, Icon, Dir string
}

var backupComponents = []backupComponent{
	{backupCompDatabase, "Datenbank", "Alle Stammdaten, Vorgänge, Benutzer, Rechte, Einstellungen, Chat-Nachrichten", "ti-database", ""},
	{backupCompUploads, "Anhänge & Bilder", "Dokumente, Datensatzbilder, Ersatzteilbilder, Handbuch-Bildschirmfotos (Ordner uploads)", "ti-paperclip", "uploads"},
	{backupCompChat, "Chat-Dateien", "Im Chat geteilte Dateien (Ordner chat_files)", "ti-message-2", chatFileDir},
}

func backupComponentByKey(k string) (backupComponent, bool) {
	for _, c := range backupComponents {
		if c.Key == k {
			return c, true
		}
	}
	return backupComponent{}, false
}

// Tabellen, die nicht gesichert/zurueckgespielt werden: Schema-Stand und
// das Sicherungs-Protokoll selbst (muss eine Wiederherstellung ueberleben).
var backupSkipTables = map[string]bool{
	"schema_migrations": true, "backup_runs": true, "backup_schedules": true, "record_change_queue": true,
}

func backupDir() string {
	if d := driveBackupDir(); d != "" { // Netzlaufwerk (drives.go)
		return d
	}
	if d := strings.TrimSpace(os.Getenv("PDH_BACKUP_DIR")); d != "" {
		return d
	}
	return "backups"
}

type backupManifest struct {
	App           string            `json:"app"`
	Format        int               `json:"format"`
	AppVersion    string            `json:"app_version,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	CreatedBy     string            `json:"created_by,omitempty"`
	Kind          string            `json:"kind"`
	SchemaVersion int               `json:"schema_version"`
	Components    []string          `json:"components"`
	Tables        []backupTable     `json:"tables,omitempty"`
	Sequences     map[string]*int64 `json:"sequences,omitempty"`
	Files         map[string]int    `json:"files,omitempty"`
}

type backupTable struct {
	Name string `json:"name"`
	Rows int64  `json:"rows"`
}

// Nur eine Sicherung/Wiederherstellung gleichzeitig.
var backupMu sync.Mutex

func (h *Handler) canBackup(r *http.Request) bool { return h.hasPerm(r, "system.backup") }

func (h *Handler) schemaVersion(ctx context.Context, q queryer) int {
	var v int
	_ = q.QueryRow(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v
}

func normalizeComponents(in []string) []string {
	var out []string
	for _, c := range backupComponents {
		for _, k := range in {
			if k == c.Key {
				out = append(out, c.Key)
				break
			}
		}
	}
	return out
}

// ── Sichern ──────────────────────────────────────────────────

// startBackupRun legt den Protokolleintrag an.
func (h *Handler) startBackupRun(ctx context.Context, fileName string, comps []string, kind, scheduleID, userID string) (string, error) {
	var id string
	err := h.db.QueryRow(ctx, `
		INSERT INTO backup_runs (file_name, components, kind, schedule_id, created_by)
		VALUES ($1, $2, $3, $4, $5) RETURNING id::text`,
		fileName, comps, kind, nullID(scheduleID), nullID(userID)).Scan(&id)
	return id, err
}

func (h *Handler) finishBackupRun(runID string, size int64, err error, msg string) {
	status := "ok"
	if err != nil {
		status, msg = "failed", err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = h.db.Exec(ctx, `UPDATE backup_runs SET status = $2, size_bytes = $3, message = NULLIF($4, ''), finished_at = NOW() WHERE id = $1::uuid`,
		runID, status, size, msg)
}

// createBackup schreibt eine Sicherung und liefert Lauf-ID und Dateiname.
func (h *Handler) createBackup(ctx context.Context, comps []string, kind, scheduleID, userID string) (string, string, error) {
	comps = normalizeComponents(comps)
	if len(comps) == 0 {
		return "", "", errors.New("bitte mindestens einen Bestandteil auswählen")
	}
	if err := os.MkdirAll(backupDir(), 0o750); err != nil {
		return "", "", fmt.Errorf("sicherungsordner: %w", err)
	}
	name := backupFileName(backupDir(), kind, time.Now())
	runID, err := h.startBackupRun(ctx, name, comps, kind, scheduleID, userID)
	if err != nil {
		return "", "", err
	}
	size, err := h.writeBackup(ctx, filepath.Join(backupDir(), name), comps, kind, userID)
	h.finishBackupRun(runID, size, err, "")
	return runID, name, err
}

func (h *Handler) writeBackup(ctx context.Context, path string, comps []string, kind, userID string) (int64, error) {
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return 0, err
	}
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	zw := zip.NewWriter(f)
	man := backupManifest{App: "PDH-Server", AppVersion: pdh.Version(), Format: 1, CreatedAt: time.Now(), Kind: kind, Components: comps, Files: map[string]int{}}
	if userID != "" {
		man.CreatedBy = h.chatUserName(ctx, userID)
	}
	for _, c := range comps {
		if c == backupCompDatabase {
			if err := h.backupDatabase(ctx, zw, &man); err != nil {
				return 0, fmt.Errorf("datenbank: %w", err)
			}
			continue
		}
		bc, _ := backupComponentByKey(c)
		n, err := backupFiles(zw, bc.Dir, "files/"+c+"/")
		if err != nil {
			return 0, fmt.Errorf("%s: %w", bc.Label, err)
		}
		man.Files[c] = n
	}
	if man.SchemaVersion == 0 {
		man.SchemaVersion = h.schemaVersion(ctx, h.db)
	}
	mw, err := zw.Create("manifest.json")
	if err != nil {
		return 0, err
	}
	enc := json.NewEncoder(mw)
	enc.SetIndent("", "  ")
	if err := enc.Encode(man); err != nil {
		return 0, err
	}
	if err := zw.Close(); err != nil {
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return 0, err
	}
	ok = true
	st, err := os.Stat(path)
	if err != nil {
		return 0, nil
	}
	return st.Size(), nil
}

func (h *Handler) backupDatabase(ctx context.Context, zw *zip.Writer, man *backupManifest) error {
	conn, err := h.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	// Konsistenter Schnappschuss ueber alle Tabellen.
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	man.SchemaVersion = h.schemaVersion(ctx, tx)
	tables, err := publicTables(ctx, tx)
	if err != nil {
		return err
	}
	for _, t := range tables {
		cols, err := tableColumns(ctx, tx, t)
		if err != nil {
			return err
		}
		if len(cols) == 0 {
			continue
		}
		w, err := zw.Create("db/" + t + ".csv")
		if err != nil {
			return err
		}
		tag, err := tx.Conn().PgConn().CopyTo(ctx, w, fmt.Sprintf(`COPY %s (%s) TO STDOUT WITH (FORMAT csv, HEADER true)`,
			pgx.Identifier{t}.Sanitize(), quoteIdents(cols)))
		if err != nil {
			return fmt.Errorf("%s: %w", t, err)
		}
		man.Tables = append(man.Tables, backupTable{Name: t, Rows: tag.RowsAffected()})
	}
	man.Sequences = map[string]*int64{}
	rows, err := tx.Query(ctx, `SELECT sequencename, last_value FROM pg_sequences WHERE schemaname = 'public'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var v *int64
		if err := rows.Scan(&name, &v); err != nil {
			return err
		}
		man.Sequences[name] = v
	}
	return rows.Err()
}

func publicTables(ctx context.Context, q queryer) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		if !backupSkipTables[t] {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

func tableColumns(ctx context.Context, q queryer, table string) ([]string, error) {
	rows, err := q.Query(ctx, `
		SELECT column_name FROM information_schema.columns
		 WHERE table_schema = 'public' AND table_name = $1 AND is_generated = 'NEVER'
		 ORDER BY ordinal_position`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func quoteIdents(cols []string) string {
	q := make([]string, len(cols))
	for i, c := range cols {
		q[i] = pgx.Identifier{c}.Sanitize()
	}
	return strings.Join(q, ", ")
}

// backupFiles packt einen Ordner rekursiv unter prefix in die ZIP-Datei.
func backupFiles(zw *zip.Writer, dir, prefix string) (int, error) {
	n := 0
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if filepath.Base(rel) == ha.MirrorIDName {
			return nil // R63: Kennung der Datei-Spiegelung gehört zum Datenträger, nicht in die Sicherung
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Name = prefix + filepath.ToSlash(rel)
		hdr.Method = zip.Deflate
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		src, err := os.Open(p)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, src)
		src.Close()
		if err != nil {
			return err
		}
		n++
		return nil
	})
	return n, err
}

// ── Wiederherstellen ─────────────────────────────────────────

func readManifest(zr *zip.Reader) (*backupManifest, error) {
	for _, f := range zr.File {
		if f.Name != "manifest.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		var m backupManifest
		if err := json.NewDecoder(io.LimitReader(rc, 16<<20)).Decode(&m); err != nil {
			return nil, fmt.Errorf("manifest unlesbar: %w", err)
		}
		if m.App != "PDH-Server" {
			return nil, errors.New("keine PDH-Sicherung")
		}
		return &m, nil
	}
	return nil, errors.New("keine PDH-Sicherung (manifest.json fehlt)")
}

// safeBackupPath liefert den Pfad einer Sicherungsdatei im Sicherungsordner.
var backupNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+\.zip$`)

func safeBackupPath(name string) (string, error) {
	if !backupNameRe.MatchString(name) {
		return "", errors.New("ungültiger Dateiname")
	}
	return filepath.Join(backupDir(), name), nil
}

// restoreBackup spielt die gewaehlten Bestandteile zurueck. testCopy: „als Testkopie“
// (testcopy.go) – braucht den Bestandteil Datenbank.
func (h *Handler) restoreBackup(ctx context.Context, name string, comps []string, userID string, testCopy bool) (string, error) {
	path, err := safeBackupPath(name)
	if err != nil {
		return "", err
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", fmt.Errorf("sicherung öffnen: %w", err)
	}
	defer zr.Close()
	man, err := readManifest(&zr.Reader)
	if err != nil {
		return "", err
	}
	if err := zipCheckSize(&zr.Reader, ""); err != nil {
		return "", err
	}
	var use []string
	for _, c := range normalizeComponents(comps) {
		for _, have := range man.Components {
			if c == have {
				use = append(use, c)
			}
		}
	}
	if len(use) == 0 {
		return "", errors.New("die Sicherung enthält keinen der gewählten Bestandteile")
	}
	if testCopy && !slices.Contains(use, backupCompDatabase) {
		return "", errors.New("„Als Testkopie“ gilt für die Datenbank – bitte auch den Bestandteil Datenbank wählen")
	}
	current := h.schemaVersion(ctx, h.db)
	if man.SchemaVersion > current {
		return "", fmt.Errorf("die Sicherung stammt von einer neueren Programmversion (Schema %d, installiert %d) – bitte zuerst PDH aktualisieren", man.SchemaVersion, current)
	}
	// Sicherheitskopie des aktuellen Stands
	if _, safety, err := h.createBackup(ctx, use, "safety", "", userID); err != nil {
		return "", fmt.Errorf("Sicherheitskopie vor der Wiederherstellung fehlgeschlagen: %w", err)
	} else {
		componentLog("backup").Info().Str("file", safety).Msg("sicherheitskopie vor wiederherstellung erstellt")
	}
	var notes []string
	for _, c := range use {
		if c == backupCompDatabase {
			h.stopConnectionJobs(ctx)
			n, err := h.restoreDatabase(ctx, &zr.Reader, man, current, testCopy)
			h.startConnectionJobs(context.Background())
			h.cacheAfterRestore(ctx) // auch nach einem Fehler: die Datenbank kann teilweise geaendert sein
			if err != nil {
				return "", fmt.Errorf("Datenbank: %w", err)
			}
			notes = append(notes, n...)
			continue
		}
		bc, _ := backupComponentByKey(c)
		n, err := restoreFiles(&zr.Reader, "files/"+c+"/", bc.Dir)
		if err != nil {
			return "", fmt.Errorf("%s: %w", bc.Label, err)
		}
		notes = append(notes, fmt.Sprintf("%s: %d Dateien zurückgespielt", bc.Label, n))
	}
	return strings.Join(notes, "\n"), nil
}

func zipEntry(zr *zip.Reader, name string) *zip.File {
	for _, f := range zr.File {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// restoredFK ist ein vor dem Laden entfernter Fremdschlüssel.
type restoredFK struct{ table, name, def string }

// restoreForeignKeys legt die gemerkten Fremdschlüssel wieder an. Hat eine
// erneut eingespielte Migration den Fremdschlüssel schon angelegt, wird er
// übersprungen. Verwaiste Verweise brechen die Wiederherstellung nicht ab.
func restoreForeignKeys(ctx context.Context, tx pgx.Tx, fks []restoredFK) ([]string, error) {
	var notes []string
	for _, f := range fks {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = $1::regclass AND conname = $2)`, f.table, f.name).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		if _, err := tx.Exec(ctx, `SAVEPOINT pdh_fk`); err != nil {
			return nil, err
		}
		add := fmt.Sprintf(`ALTER TABLE %s ADD CONSTRAINT %s %s`, f.table, pgx.Identifier{f.name}.Sanitize(), f.def)
		if _, err := tx.Exec(ctx, add); err != nil {
			if _, err2 := tx.Exec(ctx, `ROLLBACK TO SAVEPOINT pdh_fk`); err2 != nil {
				return nil, err2
			}
			if _, err3 := tx.Exec(ctx, add+" NOT VALID"); err3 != nil {
				return nil, fmt.Errorf("fremdschlüssel %s: %w", f.name, err3)
			}
			notes = append(notes, "Hinweis: verwaiste Verweise bei "+f.table+" ("+f.name+")")
		}
		if _, err := tx.Exec(ctx, `RELEASE SAVEPOINT pdh_fk`); err != nil {
			return nil, err
		}
	}
	return notes, nil
}

func (h *Handler) restoreDatabase(ctx context.Context, zr *zip.Reader, man *backupManifest, currentSchema int, testCopy bool) ([]string, error) {
	var notes []string
	conn, err := h.db.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	existing, err := publicTables(ctx, tx)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, t := range existing {
		have[t] = true
	}
	var tables []string
	for _, t := range man.Tables {
		if backupSkipTables[t.Name] || (testCopy && t.Name == "server_settings") {
			continue // Testkopie: das Testsystem behält seine Server-Einstellungen
		}
		if !have[t.Name] {
			if t.Name == "task_assignees" && have["record_assignees"] {
				continue // seit Migration 349 eine Sicht; die Daten übernimmt restoreLegacyAssignees
			}
			notes = append(notes, "Tabelle "+t.Name+" gibt es nicht mehr – übersprungen")
			continue
		}
		if zipEntry(zr, "db/"+t.Name+".csv") == nil {
			return nil, fmt.Errorf("Tabelle %s fehlt in der Sicherung", t.Name)
		}
		tables = append(tables, t.Name)
	}
	if len(tables) == 0 {
		return nil, errors.New("keine Tabellen in der Sicherung")
	}

	// 1. Fremdschluessel merken und entfernen (Reihenfolge egal beim Laden)
	var fks []restoredFK
	rows, err := tx.Query(ctx, `
		SELECT conrelid::regclass::text, conname, pg_get_constraintdef(oid)
		  FROM pg_constraint WHERE contype = 'f' AND connamespace = 'public'::regnamespace`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var f restoredFK
		if err := rows.Scan(&f.table, &f.name, &f.def); err != nil {
			rows.Close()
			return nil, err
		}
		fks = append(fks, f)
	}
	rows.Close()
	for _, f := range fks {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s DROP CONSTRAINT %s`, f.table, pgx.Identifier{f.name}.Sanitize())); err != nil {
			return nil, fmt.Errorf("fremdschlüssel %s: %w", f.name, err)
		}
	}
	// 2. Trigger (z. B. Aenderungshinweise) waehrend des Ladens aus; die Festschreibung des
	//    Lagerbuchs bleibt aus, bis alles geladen und nachgezogen ist (restore_ledger.go)
	extra, err := ledgerBeforeLoad(ctx, tx, have, tables, man.SchemaVersion)
	if err != nil {
		return nil, fmt.Errorf("lagerbuch: %w", err)
	}
	for _, t := range tables {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s DISABLE TRIGGER USER`, pgx.Identifier{t}.Sanitize())); err != nil {
			return nil, err
		}
	}
	// Entfallene Spalten, deren Inhalt eine Migration übernimmt, für das Laden wieder anlegen (restore_legacy.go)
	revived, err := reviveDroppedColumns(ctx, tx, zr, tables, man.SchemaVersion)
	if err != nil {
		return nil, err
	}
	extra = append(extra, revived...)
	// 3. Leeren und laden
	var quoted []string
	for _, t := range append(slices.Clone(tables), extra...) {
		quoted = append(quoted, pgx.Identifier{t}.Sanitize())
	}
	if _, err := tx.Exec(ctx, `TRUNCATE `+strings.Join(quoted, ", ")); err != nil {
		return nil, err
	}
	var total int64
	for _, t := range tables {
		n, err := copyTableFromZip(ctx, tx, zr, t)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t, err)
		}
		total += n
	}
	// Sicherung von vor Migration 349: Zuständige aus assigned_to und task_assignees
	if have["record_assignees"] && !slices.Contains(tables, "record_assignees") && slices.Contains(tables, "tasks") {
		if err := restoreLegacyAssignees(ctx, tx, zr); err != nil {
			return nil, fmt.Errorf("zuständige: %w", err)
		}
	}
	if err := ledgerAfterLoad(ctx, tx, tables); err != nil {
		return nil, fmt.Errorf("lagerbuch: %w", err)
	}
	// 4. Sequenzen
	for name, v := range man.Sequences {
		var exists bool
		if tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_sequences WHERE schemaname = 'public' AND sequencename = $1)`, name).Scan(&exists); !exists {
			continue
		}
		seq := pgx.Identifier{name}.Sanitize()
		if v == nil {
			_, err = tx.Exec(ctx, `SELECT setval($1::regclass, 1, false)`, seq)
		} else {
			_, err = tx.Exec(ctx, `SELECT setval($1::regclass, $2, true)`, seq, *v)
		}
		if err != nil {
			return nil, fmt.Errorf("sequenz %s: %w", name, err)
		}
	}
	for _, t := range tables {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`ALTER TABLE %s ENABLE TRIGGER USER`, pgx.Identifier{t}.Sanitize())); err != nil {
			return nil, err
		}
	}
	if err := setFrozenTriggers(ctx, tx, false); err != nil { // ENABLE TRIGGER USER schaltet sie mit ein
		return nil, err
	}
	// 5. Aeltere Sicherung: neuere Migrationen erneut anwenden (Rechte,
	//    Standardwerte, Systembenutzer ...). Alle Migrationen sind idempotent.
	if man.SchemaVersion < currentSchema {
		applied, err := reapplyMigrations(ctx, tx, man.SchemaVersion)
		if err != nil {
			return nil, err
		}
		notes = append(notes, fmt.Sprintf("Sicherung von Schema %d – %d neuere Migration(en) erneut angewendet", man.SchemaVersion, applied))
	}
	if testCopy { // behaltene Server-Einstellungen zeigen sonst auf ersetzte Benutzer
		if _, err := tx.Exec(ctx, `UPDATE server_settings SET updated_by = NULL`); err != nil {
			return nil, err
		}
	}
	// 6. Fremdschluessel wieder anlegen. Verwaiste Verweise (z. B. aus nicht
	//    gesicherten Tabellen) brechen die Wiederherstellung nicht ab.
	fkNotes, err := restoreForeignKeys(ctx, tx, fks)
	if err != nil {
		return nil, err
	}
	notes = append(notes, fkNotes...)
	if testCopy { // erst jetzt, damit abhängige Zeilen mitgehen
		if err := testCopyDisarm(ctx, tx); err != nil {
			return nil, err
		}
		notes = append(notes, "Als Testkopie: Server-Einstellungen behalten; Abgleich, Verbindungen, Push, Webhooks, Netzlaufwerke, Netz- und Gerätezugänge ausgeschaltet; E-Mail-Versand gesperrt")
	}
	if err := setFrozenTriggers(ctx, tx, true); err != nil {
		return nil, err
	}
	sealNote, err := ledgerRestoreEvent(ctx, tx, man)
	if err != nil {
		return nil, fmt.Errorf("lagerbuch: %w", err)
	}
	notes = append(notes, sealNote)
	if _, err := tx.Exec(ctx, `DELETE FROM record_change_queue`); err != nil {
		return nil, err
	}
	// Die Auslöser waren beim Laden aus: den Produktionskalender neu aufbauen lassen (production_calendar.go)
	if _, err := tx.Exec(ctx, `DO $$ BEGIN IF to_regclass('public.production_calendar_dirty') IS NOT NULL THEN
		INSERT INTO production_calendar_dirty DEFAULT VALUES; END IF; END $$`); err != nil {
		return nil, err
	}
	if err := ensurePdhSystemUser(ctx, tx); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if h.rbac != nil {
		_ = h.rbac.RefreshCache(context.Background())
	}
	// Server-Einstellungen aus der Sicherung sofort uebernehmen
	if _, err := config.ApplyDBSettings(context.Background(), h.db); err == nil {
		h.reloadLiveConfig(context.Background())
	}
	notes = append([]string{fmt.Sprintf("Datenbank: %d Tabellen, %d Datensätze zurückgespielt", len(tables), total)}, notes...)
	return notes, nil
}

func copyTableFromZip(ctx context.Context, tx pgx.Tx, zr *zip.Reader, table string) (int64, error) {
	f := zipEntry(zr, "db/"+table+".csv")
	if f == nil {
		return 0, errors.New("fehlt")
	}
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	header, err := csv.NewReader(io.LimitReader(rc, 1<<20)).Read()
	rc.Close()
	if errors.Is(err, io.EOF) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("kopfzeile: %w", err)
	}
	cur, err := tableColumns(ctx, tx, table)
	if err != nil {
		return 0, err
	}
	curSet := map[string]bool{}
	for _, c := range cur {
		curSet[c] = true
	}
	for _, c := range header {
		if !curSet[c] {
			return 0, fmt.Errorf("Spalte %s gibt es nicht mehr – die Sicherung passt nicht zu dieser Programmversion", c)
		}
	}
	rc, err = f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	tag, err := tx.Conn().PgConn().CopyFrom(ctx, rc, fmt.Sprintf(`COPY %s (%s) FROM STDIN WITH (FORMAT csv, HEADER true)`,
		pgx.Identifier{table}.Sanitize(), quoteIdents(header)))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// restoreLegacyAssignees reicht die alte Aufgaben-Zuweisung an die zentrale Schreibstelle weiter.
func restoreLegacyAssignees(ctx context.Context, tx pgx.Tx, zr *zip.Reader) error {
	f := zipEntry(zr, "db/task_assignees.csv")
	if f == nil {
		return assignees.RestoreLegacy(ctx, tx, nil, nil)
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	header, err := csv.NewReader(io.LimitReader(rc, 1<<20)).Read()
	rc.Close()
	if errors.Is(err, io.EOF) {
		return assignees.RestoreLegacy(ctx, tx, nil, nil)
	}
	if err != nil {
		return err
	}
	if rc, err = f.Open(); err != nil {
		return err
	}
	defer rc.Close()
	return assignees.RestoreLegacy(ctx, tx, header, rc)
}

var migrationFileRe = regexp.MustCompile(`^(\d+)_.*\.up\.sql$`)

func reapplyMigrations(ctx context.Context, tx pgx.Tx, after int) (int, error) {
	files := pdh.Migrations() // die des laufenden Programms, nicht die des Quellordners
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return 0, fmt.Errorf("migrationen lesen: %w", err)
	}
	type mig struct {
		v    int
		name string
	}
	var ms []mig
	for _, e := range entries {
		m := migrationFileRe.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		v, _ := strconv.Atoi(m[1])
		if v > after {
			ms = append(ms, mig{v, e.Name()})
		}
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].v < ms[j].v })
	for _, m := range ms {
		sql, err := fs.ReadFile(files, m.name)
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, string(sql)); err != nil {
			return 0, fmt.Errorf("migration %s erneut anwenden: %w", m.name, err)
		}
	}
	return len(ms), nil
}

// ensurePdhSystemUser stellt den Absender der Systemhinweise sicher
// (z. B. nach Wiederherstellung einer aelteren Sicherung).
func ensurePdhSystemUser(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO users (id, username, email, password_hash, first_name, last_name, role, active, is_bot)
		VALUES ($1::uuid, 'pdh-system', 'pdh-system@localhost', '!', 'Service', '', 'worker', false, true)
		ON CONFLICT DO NOTHING`, pdhSystemUserID)
	if err != nil {
		return err
	}
	// Hier pflegt das System das Gast-Konto selbst: der Datenbankschutz (Migration 272) wird für diese
	// Transaktion freigegeben (gilt nur bis zu deren Ende).
	if _, err := tx.Exec(ctx, `SELECT set_config('pdh.allow_guest_change', 'on', true)`); err != nil {
		return err
	}
	// Gast des Direktlinks (Meldungen ohne Anmeldung): immer im gesperrten Sollzustand (wie Migration 272).
	// Ein anderes Konto mit seinem Namen oder seiner E-Mail bricht die Wiederherstellung ab – nicht still weiter.
	_, err = tx.Exec(ctx, `
		INSERT INTO users (id, username, email, password_hash, first_name, last_name, role, active, is_bot, is_system_user, department_id)
		VALUES ($1::uuid, 'pdh-guest', 'pdh-guest@localhost', '!', 'Gast', '', 'worker', false, true, false, NULL)
		ON CONFLICT (id) DO UPDATE SET username = 'pdh-guest', email = 'pdh-guest@localhost', password_hash = '!',
			first_name = 'Gast', last_name = '', role = 'worker', active = false, is_bot = true,
			is_system_user = false, department_id = NULL`, pdhGuestUserID)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return errors.New("Wiederherstellung abgebrochen: ein anderes Konto belegt den Namen „pdh-guest“ oder die Adresse „pdh-guest@localhost“ des Gast-Kontos – bitte umbenennen und noch einmal versuchen")
	}
	return err
}

// backupUploadLimit: größte erlaubte hochgeladene Sicherung (Vorgabe 20 GB, PDH_BACKUP_UPLOAD_MAX_GB).
func backupUploadLimit() int64 {
	return backupGBEnv("PDH_BACKUP_UPLOAD_MAX_GB", 20)
}

// backupUnpackLimit: größte erlaubte Gesamtgröße der entpackten Dateien (Vorgabe 200 GB,
// PDH_BACKUP_UNPACK_MAX_GB) – schützt vor Archiven, die beim Entpacken die Platte füllen.
func backupUnpackLimit() int64 {
	return backupGBEnv("PDH_BACKUP_UNPACK_MAX_GB", 200)
}

// Platz, den laufende Uploads schon beanspruchen (gleichzeitige Uploads teilen sich den freien Platz).
var (
	uploadMu       sync.Mutex
	uploadInFlight int64
)

// uploadReserve: wie viele Bytes dieser Upload höchstens schreiben darf – die Grenze, der freie
// Platz abzüglich einer Reserve (mindestens 1 GB oder 5 %) und abzüglich laufender Uploads.
// Die Rückgabe gibt den Platz wieder frei.
func uploadReserve(limit int64) (int64, func()) {
	capBytes := limit
	if _, free := diskUsage(backupDir()); free > 0 && int64(free) > 0 {
		f := int64(free)
		reserve := f / 20
		if reserve < 1<<30 {
			reserve = 1 << 30
		}
		uploadMu.Lock()
		avail := f - reserve - uploadInFlight
		if avail < 0 {
			avail = 0
		}
		if avail < capBytes {
			capBytes = avail
		}
		uploadInFlight += capBytes
		uploadMu.Unlock()
		return capBytes, func() { uploadMu.Lock(); uploadInFlight -= capBytes; uploadMu.Unlock() }
	}
	return capBytes, func() {}
}

func backupGBEnv(key string, def int64) int64 {
	if v, err := strconv.ParseInt(strings.TrimSpace(os.Getenv(key)), 10, 64); err == nil && v > 0 && v < 1<<20 {
		def = v
	}
	return def << 30
}

// zipCheckSize: jeder Eintrag einzeln und die Summe aller Einträge mit dem Präfix gegen die Grenze
// (gesättigt addiert – kein Überlauf durch erfundene Größenangaben). Präfix "" = ganzes Archiv
// samt der Datenbank-CSV.
func zipCheckSize(zr *zip.Reader, prefix string) error {
	limit := uint64(backupUnpackLimit())
	var sum uint64
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, prefix) {
			continue
		}
		if f.UncompressedSize64 > limit {
			return fmt.Errorf("die Sicherung ist entpackt zu groß (über %d GB)", limit>>30)
		}
		if sum > limit-f.UncompressedSize64 {
			return fmt.Errorf("die Sicherung ist entpackt zu groß (über %d GB)", limit>>30)
		}
		sum += f.UncompressedSize64
	}
	return nil
}

func restoreFiles(zr *zip.Reader, prefix, dir string) (int, error) {
	n := 0
	root, err := filepath.Abs(dir)
	if err != nil {
		return 0, err
	}
	if err := zipCheckSize(zr, prefix); err != nil {
		return 0, err
	}
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, prefix) || strings.HasSuffix(f.Name, "/") {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 || f.Mode()&os.ModeDevice != 0 || f.Mode()&os.ModeNamedPipe != 0 {
			continue // nur gewöhnliche Dateien, nie Verknüpfungen oder Geräte
		}
		if path.Base(f.Name) == ha.MirrorIDName {
			// R63: auch aus älteren Sicherungen nie zurück – auf einem neuen Datenträger muss die
			// Kennung fehlen, sonst löschte die Spiegelung am Partner ohne Bestätigung
			continue
		}
		rel := filepath.FromSlash(strings.TrimPrefix(f.Name, prefix))
		target := filepath.Join(root, rel)
		if !strings.HasPrefix(target, root+string(os.PathSeparator)) {
			return n, fmt.Errorf("unzulässiger Pfad in der Sicherung: %s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return n, err
		}
		rc, err := f.Open()
		if err != nil {
			return n, err
		}
		out, err := os.Create(target)
		if err != nil {
			rc.Close()
			return n, err
		}
		var cn int64
		cn, err = io.Copy(out, io.LimitReader(rc, int64(f.UncompressedSize64)+1)) // nie mehr als angekündigt
		rc.Close()
		if err == nil && uint64(cn) > f.UncompressedSize64 {
			err = fmt.Errorf("unzulässige Größe in der Sicherung: %s", f.Name)
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// ── Zeitplaene ───────────────────────────────────────────────

type backupSchedule struct {
	ID, Name, Frequency, TimeOfDay   string
	Weekday, Monthday, KeepCount     int
	Components                       []string
	Enabled                          bool
	LastRun, LastStatus, LastMessage string
	Description                      string
}

var weekdayNames = []string{"Sonntag", "Montag", "Dienstag", "Mittwoch", "Donnerstag", "Freitag", "Samstag"}

func backupCronSpec(s backupSchedule) string {
	t, err := time.Parse("15:04", s.TimeOfDay)
	if err != nil {
		t, _ = time.Parse("15:04", "03:00")
	}
	switch s.Frequency {
	case "weekly":
		return fmt.Sprintf("%d %d * * %d", t.Minute(), t.Hour(), s.Weekday%7)
	case "monthly":
		md := s.Monthday
		if md < 1 || md > 28 {
			md = 1
		}
		return fmt.Sprintf("%d %d %d * *", t.Minute(), t.Hour(), md)
	}
	return fmt.Sprintf("%d %d * * *", t.Minute(), t.Hour())
}

func describeSchedule(s backupSchedule) string {
	switch s.Frequency {
	case "weekly":
		return fmt.Sprintf("wöchentlich, %s %s Uhr", weekdayNames[s.Weekday%7], s.TimeOfDay)
	case "monthly":
		return fmt.Sprintf("monatlich am %d., %s Uhr", s.Monthday, s.TimeOfDay)
	}
	return "täglich " + s.TimeOfDay + " Uhr"
}

func (h *Handler) loadBackupSchedules(ctx context.Context, onlyEnabled bool) ([]backupSchedule, error) {
	q := `SELECT id::text, name, frequency, time_of_day, weekday, monthday, components, keep_count, enabled,
	             COALESCE(to_char(last_run_at, 'DD.MM.YYYY HH24:MI'), ''), COALESCE(last_status, ''), COALESCE(last_message, '')
	        FROM backup_schedules`
	if onlyEnabled {
		q += ` WHERE enabled`
	}
	rows, err := h.db.Query(ctx, q+` ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []backupSchedule
	for rows.Next() {
		var s backupSchedule
		if err := rows.Scan(&s.ID, &s.Name, &s.Frequency, &s.TimeOfDay, &s.Weekday, &s.Monthday, &s.Components, &s.KeepCount, &s.Enabled,
			&s.LastRun, &s.LastStatus, &s.LastMessage); err != nil {
			return nil, err
		}
		s.Description = describeSchedule(s)
		out = append(out, s)
	}
	return out, rows.Err()
}

// StartBackupSchedules plant alle aktiven Zeitplaene ein (Start und nach Aenderung).
func (h *Handler) StartBackupSchedules(ctx context.Context) {
	if h.db == nil || h.exportCron == nil {
		return
	}
	all, err := h.loadBackupSchedules(ctx, false)
	if err != nil {
		componentLog("backup").Error().Err(err).Msg("sicherungszeitplaene laden")
		return
	}
	for _, s := range all {
		id := "backup:" + s.ID
		if !s.Enabled {
			h.exportCron.Unschedule(id)
			continue
		}
		sid := s.ID
		if err := h.exportCron.Schedule(id, backupCronSpec(s), func() { h.runCronBackup(sid) }); err != nil {
			componentLog("backup").Error().Err(err).Str("schedule", s.Name).Msg("sicherungszeitplan einplanen")
		}
	}
}

// backupCronMinGap: Abstand, unter dem ein geplanter Lauf entfällt. Bei der
// Umstellung auf Winterzeit gibt es 02:00–02:59 zweimal, cron startet dann
// denselben Zeitplan zweimal. Zeitpläne laufen höchstens täglich.
const backupCronMinGap = 90 * time.Minute

// runCronBackup: Aufruf durch den Zeitplan – entfällt, wenn derselbe Zeitplan
// vor weniger als backupCronMinGap gestartet wurde (auch über „Jetzt ausführen“).
// Massgeblich ist der Beginn (backup_runs.started_at): last_run_at steht erst
// am Ende, eine lange Sicherung kann beim zweiten 02:00 noch laufen. Wartet ein
// Lauf noch auf backupMu (anderer Zeitplan sichert), hat er keine Zeile – dafür
// merkt sich backupCronClaim den Start im Speicher, bevor gewartet wird.
func (h *Handler) runCronBackup(scheduleID string) {
	if !backupCronClaim(scheduleID, time.Now()) {
		componentLog("backup").Info().Str("schedule", scheduleID).Msg("geplante sicherung übersprungen: zeitplan wurde vor weniger als 90 minuten gestartet (z. b. zeitumstellung im herbst)")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	recent := h.backupStartedRecently(ctx, scheduleID, backupCronMinGap)
	cancel()
	if recent {
		componentLog("backup").Info().Str("schedule", scheduleID).Msg("geplante sicherung übersprungen: zeitplan lief vor weniger als 90 minuten (z. b. zeitumstellung im herbst)")
		return
	}
	h.runScheduledBackup(scheduleID)
}

func (h *Handler) runScheduledBackup(scheduleID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	var s backupSchedule
	if err := h.db.QueryRow(ctx, `SELECT name, components, keep_count, enabled FROM backup_schedules WHERE id = $1::uuid`, scheduleID).
		Scan(&s.Name, &s.Components, &s.KeepCount, &s.Enabled); err != nil || !s.Enabled {
		return
	}
	backupMu.Lock()
	_, name, err := h.createBackup(ctx, s.Components, "scheduled", scheduleID, "")
	backupMu.Unlock()
	status, msg := "ok", name
	if err != nil {
		status, msg = "failed", err.Error()
		componentLog("backup").Error().Err(err).Str("schedule", s.Name).Msg("geplante sicherung fehlgeschlagen")
		h.notifyAdmins(ctx, fmt.Sprintf("⚠️ **Datensicherung fehlgeschlagen**\nZeitplan: %s\nFehler: %s\nBitte unter Verwaltung → Datensicherung prüfen.", s.Name, err.Error()))
	} else {
		h.pruneScheduleBackups(ctx, scheduleID, s.KeepCount)
	}
	_, _ = h.db.Exec(ctx, `UPDATE backup_schedules SET last_run_at = NOW(), last_status = $2, last_message = $3 WHERE id = $1::uuid`, scheduleID, status, msg)
}

// pruneScheduleBackups behaelt nur die neuesten keep Sicherungen eines Zeitplans.
func (h *Handler) pruneScheduleBackups(ctx context.Context, scheduleID string, keep int) {
	if keep < 1 {
		return
	}
	rows, err := h.db.Query(ctx, `
		SELECT id::text, file_name FROM backup_runs
		 WHERE schedule_id = $1::uuid AND kind = 'scheduled' AND status = 'ok'
		 ORDER BY started_at DESC OFFSET $2`, scheduleID, keep)
	if err != nil {
		return
	}
	type old struct{ id, name string }
	var olds []old
	for rows.Next() {
		var o old
		if rows.Scan(&o.id, &o.name) == nil {
			olds = append(olds, o)
		}
	}
	rows.Close()
	for _, o := range olds {
		if p, err := safeBackupPath(o.name); err == nil {
			_ = os.Remove(p)
		}
		_, _ = h.db.Exec(ctx, `DELETE FROM backup_runs WHERE id = $1::uuid`, o.id)
	}
}

// ── Web ──────────────────────────────────────────────────────

type backupFileView struct {
	ID, Name, Kind, KindLabel, At, By, Size string
	Components                              []string
	SchemaVersion                           int
	Missing                                 bool
}

type backupRunView struct {
	At, Kind, KindLabel, File, Status, Message, By, Duration string
}

type BackupPageData struct {
	BaseData
	Tab           string
	Components    []backupComponent
	Files         []backupFileView
	Schedules     []backupSchedule
	Runs          []backupRunView
	RunsBar       SortBar
	Running       bool
	Dir           string
	SchemaVersion int
	Weekdays      []string
	RestoreFile   string
	OnUpdate      bool
	OnUpdateKeep  int
	TestCopy      bool // Hinweis: dieses System ist eine Testkopie
	Msg, Err      string
}

var backupKindLabels = map[string]string{
	"manual": "Manuell", "scheduled": "Zeitplan", "update": "Vor Update", "safety": "Sicherheitskopie", "uploaded": "Hochgeladen", "restore": "Wiederherstellung", "imports": "Vor Importe löschen", "it_delete": "Vor IT-Assets löschen",
}

// commaNum: eine Nachkommastelle mit Komma, wie überall in der Oberfläche.
func commaNum(v float64) string {
	return strings.Replace(strconv.FormatFloat(v, 'f', 1, 64), ".", ",", 1)
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return commaNum(float64(n)/(1<<30)) + " GB"
	case n >= 1<<20:
		return commaNum(float64(n)/(1<<20)) + " MB"
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func (h *Handler) BackupPage(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	d := BackupPageData{
		BaseData: h.baseData(r, "backup", "Datensicherung", "Datensicherung"),
		Tab:      q.Get("tab"), Components: backupComponents, Dir: backupDir(), Weekdays: weekdayNames,
		RestoreFile: q.Get("file"), Msg: q.Get("msg"), Err: q.Get("err"), SchemaVersion: h.schemaVersion(ctx, h.db),
	}
	if d.Tab == "" {
		d.Tab = "backups"
	}
	d.TestCopy = h.testCopyActive(ctx)
	d.OnUpdate = h.appSetting(ctx, keyBackupOnUpdate, "1") == "1"
	d.OnUpdateKeep = atoiDefault(h.appSetting(ctx, keyBackupOnUpdateKeep, "5"), 5)
	if abs, err := filepath.Abs(d.Dir); err == nil {
		d.Dir = abs
	}
	rows, err := h.db.Query(ctx, `
		SELECT b.id::text, b.file_name, b.kind, to_char(b.started_at, 'DD.MM.YYYY HH24:MI'),
		       COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''), b.size_bytes, b.components
		  FROM backup_runs b LEFT JOIN users u ON u.id = b.created_by
		 WHERE b.status = 'ok' AND b.kind <> 'restore' ORDER BY b.started_at DESC LIMIT 200`)
	if err == nil {
		for rows.Next() {
			var f backupFileView
			var size int64
			if rows.Scan(&f.ID, &f.Name, &f.Kind, &f.At, &f.By, &size, &f.Components) == nil {
				f.KindLabel, f.Size = backupKindLabels[f.Kind], humanSize(size)
				if p, err := safeBackupPath(f.Name); err != nil {
					f.Missing = true
				} else if _, err := os.Stat(p); err != nil {
					f.Missing = true
				}
				d.Files = append(d.Files, f)
			}
		}
		rows.Close()
	} else {
		d.Err = err.Error()
	}
	d.Schedules, _ = h.loadBackupSchedules(ctx, false)
	backupMode := h.sortMode(r, "backups")
	d.Runs, d.Running = h.backupRuns(ctx, backupMode)
	d.RunsBar = h.sortBar(r, "backups", backupMode, r.URL.Path+"?tab=log", "")
	h.render(w, "backup", d)
}

// backupRuns: Reiter „Protokoll“ – die letzten 100 Läufe in der gewählten Sortierung (die
// Auswahl der 100 trifft die Datenbank, auch bei „älteste zuerst“). running: läuft gerade
// eine Sicherung (unabhängig von der Sortierung und vom Ausschnitt).
func (h *Handler) backupRuns(ctx context.Context, mode listsort.Mode) (runs []backupRunView, running bool) {
	rows, err := h.db.Query(ctx, `
		SELECT to_char(b.started_at, 'DD.MM.YYYY HH24:MI:SS'), b.kind, b.file_name, b.status, COALESCE(b.message, ''),
		       COALESCE(TRIM(u.first_name || ' ' || u.last_name), ''),
		       COALESCE(EXTRACT(EPOCH FROM (b.finished_at - b.started_at))::int, -1)
		  FROM backup_runs b LEFT JOIN users u ON u.id = b.created_by
		 ORDER BY `+logOrderSQL(mode, "b.started_at", "NULLIF(TRIM(u.first_name || ' ' || u.last_name), '')", "b.kind")+`, b.id LIMIT 100`)
	if err != nil {
		componentLog("backup").Error().Err(err).Msg("protokoll lesen")
		return nil, false
	}
	defer rows.Close()
	for rows.Next() {
		var v backupRunView
		var secs int
		if rows.Scan(&v.At, &v.Kind, &v.File, &v.Status, &v.Message, &v.By, &secs) == nil {
			v.KindLabel = backupKindLabels[v.Kind]
			if secs >= 0 {
				v.Duration = (time.Duration(secs) * time.Second).String()
			}
			runs = append(runs, v)
		}
	}
	if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM backup_runs WHERE status = 'running')`).Scan(&running); err != nil {
		componentLog("backup").Error().Err(err).Msg("laufende sicherung prüfen")
	}
	return runs, running
}

func backupRedirect(w http.ResponseWriter, r *http.Request, tab, msg string, err error) {
	v := url.Values{"tab": {tab}}
	if err != nil {
		v.Set("err", err.Error())
	} else if msg != "" {
		v.Set("msg", msg)
	}
	http.Redirect(w, r, "/admin/backup?"+v.Encode(), http.StatusSeeOther)
}

// BackupCreateWeb: POST /admin/backup/create - laeuft im Hintergrund.
func (h *Handler) BackupCreateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	comps := normalizeComponents(r.Form["component"])
	if len(comps) == 0 {
		backupRedirect(w, r, "backups", "", errors.New("Bitte mindestens einen Bestandteil auswählen."))
		return
	}
	if !backupMu.TryLock() {
		backupRedirect(w, r, "backups", "", errors.New("Es läuft bereits eine Sicherung oder Wiederherstellung."))
		return
	}
	uid := getUser(r).ID
	go func() {
		defer backupMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()
		if _, _, err := h.createBackup(ctx, comps, "manual", "", uid); err != nil {
			componentLog("backup").Error().Err(err).Msg("manuelle sicherung fehlgeschlagen")
		}
	}()
	backupRedirect(w, r, "log", "Sicherung gestartet – sie erscheint nach Abschluss in der Liste.", nil)
}

func (h *Handler) backupRunFile(ctx context.Context, id string) (string, string, error) {
	var name string
	if err := h.db.QueryRow(ctx, `SELECT file_name FROM backup_runs WHERE id = $1::uuid AND kind <> 'restore'`, id).Scan(&name); err != nil {
		return "", "", errors.New("Sicherung nicht gefunden")
	}
	p, err := safeBackupPath(name)
	return name, p, err
}

// noTransferDeadline hebt die Fristen des Servers (15 s Lesen, 120 s
// Schreiben) für das Übertragen großer Sicherungsdateien auf. Erst nach der
// Rechteprüfung aufrufen.
func noTransferDeadline(w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
}

// BackupDownloadWeb: GET /admin/backup/files/{id}
func (h *Handler) BackupDownloadWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	name, p, err := h.backupRunFile(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	noTransferDeadline(w)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, p)
}

// BackupDeleteWeb: POST /admin/backup/files/{id}/delete
func (h *Handler) BackupDeleteWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	_, p, err := h.backupRunFile(r.Context(), id)
	if err == nil {
		if rmErr := os.Remove(p); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = rmErr
		}
	}
	if err == nil {
		_, err = h.db.Exec(r.Context(), `DELETE FROM backup_runs WHERE id = $1::uuid`, id)
	}
	backupRedirect(w, r, "backups", "Sicherung gelöscht.", err)
}

// BackupUploadWeb: POST /admin/backup/upload - externe Sicherung einspielen
func (h *Handler) BackupUploadWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	noTransferDeadline(w)
	limit := backupUploadLimit()
	if _, free := diskUsage(backupDir()); free > 0 && r.ContentLength > 0 && uint64(r.ContentLength) > free {
		backupRedirect(w, r, "backups", "", errors.New("Im Sicherungsordner ist nicht genug Platz frei für diese Datei."))
		return
	}
	if r.ContentLength > limit {
		backupRedirect(w, r, "backups", "", fmt.Errorf("Die Datei ist zu groß – höchstens %d GB (Einstellung PDH_BACKUP_UPLOAD_MAX_GB).", limit>>30))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	err := func() error {
		mr, err := r.MultipartReader()
		if err != nil {
			return errors.New("bitte eine ZIP-Datei auswählen")
		}
		for {
			part, err := mr.NextPart()
			if err == io.EOF {
				return errors.New("keine Datei empfangen")
			}
			if err != nil {
				return err
			}
			if part.FormName() != "file" {
				continue
			}
			// Nur ZIP-Archive: die ersten Bytes müssen eine ZIP-Kopfkennung sein (kein Inhalt anderer Art auf die Platte).
			head := make([]byte, 4)
			if _, err := io.ReadFull(part, head); err != nil || !(string(head) == "PK\x03\x04" || string(head) == "PK\x05\x06") {
				return errors.New("die Datei ist kein gültiges ZIP-Archiv")
			}
			// hoechstens so viel lesen, wie Grenze und freier Platz erlauben (auch ohne Content-Length)
			capBytes, release := uploadReserve(limit)
			defer release()
			src := io.LimitReader(io.MultiReader(bytes.NewReader(head), part), capBytes+1)
			if err := os.MkdirAll(backupDir(), 0o750); err != nil {
				return err
			}
			var rnd [3]byte
			_, _ = rand.Read(rnd[:])
			name := fmt.Sprintf("pdh-backup-%s-%x-uploaded.zip", time.Now().Format("20060102-150405"), rnd)
			p, _ := safeBackupPath(name)
			out, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
			if err != nil {
				return err
			}
			size, err := io.Copy(out, src)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err == nil && size > capBytes {
				err = errors.New("Die Datei ist zu groß oder im Sicherungsordner ist nicht genug Platz frei.")
			}
			if err != nil {
				os.Remove(p)
				return err
			}
			zr, err := zip.OpenReader(p)
			if err != nil {
				os.Remove(p)
				return errors.New("die Datei ist kein gültiges ZIP-Archiv")
			}
			man, err := readManifest(&zr.Reader)
			zr.Close()
			if err != nil {
				os.Remove(p)
				return err
			}
			_, err = h.db.Exec(r.Context(), `
				INSERT INTO backup_runs (file_name, size_bytes, components, kind, status, message, created_by, finished_at)
				VALUES ($1, $2, $3, 'uploaded', 'ok', $4, $5, NOW())`,
				name, size, man.Components, "Original vom "+man.CreatedAt.Local().Format("02.01.2006 15:04"), nullID(getUser(r).ID))
			return err
		}
	}()
	backupRedirect(w, r, "backups", "Sicherung hochgeladen – sie kann jetzt wiederhergestellt werden.", err)
}

// BackupRestoreWeb: POST /admin/backup/files/{id}/restore (confirm=WIEDERHERSTELLEN)
func (h *Handler) BackupRestoreWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	if strings.TrimSpace(r.FormValue("confirm")) != "WIEDERHERSTELLEN" {
		backupRedirect(w, r, "backups", "", errors.New("Zur Bestätigung bitte WIEDERHERSTELLEN eintippen."))
		return
	}
	name, _, err := h.backupRunFile(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		backupRedirect(w, r, "backups", "", err)
		return
	}
	comps := normalizeComponents(r.Form["component"])
	if len(comps) == 0 {
		backupRedirect(w, r, "backups", "", errors.New("Bitte mindestens einen Bestandteil zum Wiederherstellen auswählen."))
		return
	}
	testCopy := r.FormValue("testcopy") == "1"
	if testCopy && !slices.Contains(comps, backupCompDatabase) {
		backupRedirect(w, r, "backups", "", errors.New("„Als Testkopie“ gilt für die Datenbank – bitte auch den Bestandteil Datenbank wählen."))
		return
	}
	if !backupMu.TryLock() {
		backupRedirect(w, r, "backups", "", errors.New("Es läuft bereits eine Sicherung oder Wiederherstellung."))
		return
	}
	u := getUser(r)
	who := strings.TrimSpace(u.FirstName + " " + u.LastName)
	go func() {
		defer backupMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Hour)
		defer cancel()
		runID, err := h.startBackupRun(ctx, name, comps, "restore", "", u.ID)
		if err != nil {
			componentLog("backup").Error().Err(err).Msg("wiederherstellung: protokoll")
			return
		}
		h.notifyAdmins(ctx, fmt.Sprintf("♻️ **Wiederherstellung gestartet** von %s\nSicherung: %s\nBestandteile: %s", who, name, strings.Join(componentLabels(comps), ", ")))
		notes, err := h.restoreBackup(ctx, name, comps, u.ID, testCopy)
		h.finishBackupRun(runID, 0, err, notes)
		if err != nil {
			componentLog("backup").Error().Err(err).Str("file", name).Msg("wiederherstellung fehlgeschlagen")
			h.notifyAdmins(ctx, "⚠️ **Wiederherstellung fehlgeschlagen** – der bisherige Datenbestand ist unverändert.\nFehler: "+err.Error())
			return
		}
		h.notifyAdmins(ctx, "✅ **Wiederherstellung abgeschlossen**\n"+notes)
	}()
	backupRedirect(w, r, "log", "Wiederherstellung gestartet. Vorher wird automatisch eine Sicherheitskopie erstellt. Alle Administratoren werden per Chat informiert.", nil)
}

func componentLabels(keys []string) []string {
	var out []string
	for _, k := range keys {
		if c, ok := backupComponentByKey(k); ok {
			out = append(out, c.Label)
		}
	}
	return out
}

// BackupScheduleSaveWeb: POST /admin/backup/schedules (id leer = neu)
func (h *Handler) BackupScheduleSaveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	_ = r.ParseForm()
	s := backupSchedule{
		ID: r.FormValue("id"), Name: strings.TrimSpace(r.FormValue("name")), Frequency: r.FormValue("frequency"),
		TimeOfDay: r.FormValue("time_of_day"), Weekday: formInt(r, "weekday", 1), Monthday: formInt(r, "monthday", 1),
		KeepCount: formInt(r, "keep_count", 7), Components: normalizeComponents(r.Form["component"]), Enabled: r.FormValue("enabled") == "1",
	}
	err := func() error {
		if s.Name == "" {
			return errors.New("Bitte einen Namen angeben.")
		}
		if len(s.Components) == 0 {
			return errors.New("Bitte mindestens einen Bestandteil auswählen.")
		}
		if _, err := time.Parse("15:04", s.TimeOfDay); err != nil {
			return errors.New("Bitte eine Uhrzeit im Format HH:MM angeben.")
		}
		switch s.Frequency {
		case "daily", "weekly", "monthly":
		default:
			return errors.New("Unbekannte Häufigkeit.")
		}
		if s.Monthday < 1 || s.Monthday > 28 {
			return errors.New("Tag im Monat bitte zwischen 1 und 28 wählen.")
		}
		if s.KeepCount < 1 || s.KeepCount > 365 {
			return errors.New("Aufbewahrung bitte zwischen 1 und 365 Sicherungen.")
		}
		ctx := r.Context()
		if s.ID == "" {
			return h.db.QueryRow(ctx, `
				INSERT INTO backup_schedules (name, frequency, time_of_day, weekday, monthday, components, keep_count, enabled, created_by)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
				s.Name, s.Frequency, s.TimeOfDay, s.Weekday%7, s.Monthday, s.Components, s.KeepCount, s.Enabled, nullID(getUser(r).ID)).Scan(&s.ID)
		}
		_, err := h.db.Exec(ctx, `
			UPDATE backup_schedules SET name = $2, frequency = $3, time_of_day = $4, weekday = $5, monthday = $6,
			       components = $7, keep_count = $8, enabled = $9 WHERE id = $1::uuid`,
			s.ID, s.Name, s.Frequency, s.TimeOfDay, s.Weekday%7, s.Monthday, s.Components, s.KeepCount, s.Enabled)
		return err
	}()
	if err == nil {
		h.StartBackupSchedules(r.Context())
	}
	backupRedirect(w, r, "schedules", "Zeitplan gespeichert: "+describeSchedule(s)+".", err)
}

// BackupScheduleActionWeb: POST /admin/backup/schedules/{id}/{action} (toggle|delete|run)
func (h *Handler) BackupScheduleActionWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	var err error
	msg := "Erledigt."
	switch chi.URLParam(r, "action") {
	case "toggle":
		_, err = h.db.Exec(ctx, `UPDATE backup_schedules SET enabled = NOT enabled WHERE id = $1::uuid`, id)
	case "delete":
		h.exportCron.Unschedule("backup:" + id)
		_, err = h.db.Exec(ctx, `DELETE FROM backup_schedules WHERE id = $1::uuid`, id)
		msg = "Zeitplan gelöscht (vorhandene Sicherungen bleiben erhalten)."
	case "run":
		go h.runScheduledBackup(id)
		backupRedirect(w, r, "log", "Sicherung nach Zeitplan gestartet.", nil)
		return
	default:
		err = errors.New("unbekannte Aktion")
	}
	if err == nil {
		h.StartBackupSchedules(ctx)
	}
	backupRedirect(w, r, "schedules", msg, err)
}

// markStaleBackupRuns: beim Start haengengebliebene Laeufe (Neustart waehrend
// einer Sicherung) als fehlgeschlagen markieren und halbe Dateien entfernen.
func (h *Handler) markStaleBackupRuns(ctx context.Context) {
	_, _ = h.db.Exec(ctx, `UPDATE backup_runs SET status = 'failed', message = 'durch Neustart abgebrochen', finished_at = NOW() WHERE status = 'running'`)
	if parts, err := filepath.Glob(filepath.Join(backupDir(), "*.zip.part")); err == nil {
		for _, p := range parts {
			_ = os.Remove(p)
		}
	}
}

// StartBackupSystem: beim Programmstart aufrufen.
func (h *Handler) StartBackupSystem(ctx context.Context) {
	if h.db == nil {
		return
	}
	if !h.maintSkip("sicherung-aufraeumen") { // Start während der Sperre: nicht schreiben
		h.markStaleBackupRuns(ctx)
	}
	h.StartBackupSchedules(ctx) // Läufe über exportCron (Wartungssperre dort)
	go h.drWatch(ctx)           // Ausfallschutz: Alarme an die Admins (dr.go)
	go h.haWatch(ctx)           // Ausfallschutz pdh-ha: Alarme an die Admins (ha_watch.go)
}

// ── Automatische Vollsicherung bei jedem Update ─────────────
//
// Laeuft beim Start, bevor die Datenbank-Migrationen angewendet werden:
// Ist eine neue Programmversion installiert (anderer Build-Commit) oder
// stehen Migrationen an, wird der bisherige Stand komplett gesichert -
// egal ob das Update ueber Core-Einstellungen, den Installer oder von Hand
// eingespielt wurde.

const (
	keyBackupOnUpdate     = "backup.on_update"      // "1" (Standard) | "0"
	keyBackupOnUpdateKeep = "backup.on_update_keep" // Anzahl, Standard 5
	keyUpdateLastCommit   = "update.last_started_commit"
	keyUpdateLastVersion  = "update.last_started_version"
)

// updateBackupRetry: Wartezeit, bevor ein nicht lesbarer Migrationsstand erneut geprüft wird (Tests verkürzen sie).
var updateBackupRetry = 5 * time.Second

// BackupBeforeUpdate erstellt bei Bedarf die Vollsicherung. Bei einem Fehler – auch, wenn sich nicht feststellen
// lässt, ob Migrationen anstehen – bricht der Start ab, bevor Migrationen laufen. Frische Datenbank: nichts zu tun.
func BackupBeforeUpdate(ctx context.Context, pool *pgxpool.Pool, commit string, migrations fs.FS) error {
	h := &Handler{db: pool}
	lg := componentLog("backup")
	pending, initialized, err := database.PendingMigrations(ctx, pool, migrations)
	for try := 1; err != nil; try++ {
		lg.Warn().Err(err).Int("versuch", try).Msg("update-sicherung: migrationsstand nicht lesbar")
		if try == 3 { // nie „nichts zu sichern“ annehmen: danach liefen Migrationen ohne Sicherung
			return fmt.Errorf("Datenbankstand nicht lesbar, ob eine Sicherung nötig ist, bleibt offen: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("Datenbankstand nicht lesbar: %w", ctx.Err())
		case <-time.After(updateBackupRetry):
		}
		pending, initialized, err = database.PendingMigrations(ctx, pool, migrations)
	}
	if !initialized {
		return nil // frische Installation - nichts zu sichern
	}
	if tableExists(ctx, pool, "server_settings") { // z. B. Sicherungsordner aus der Datenbank
		_, _ = config.ApplyDBSettings(ctx, pool)
	}
	settingsOK := tableExists(ctx, pool, "app_settings")
	get := func(k, def string) string {
		if !settingsOK {
			return def
		}
		return h.appSetting(ctx, k, def)
	}
	last := get(keyUpdateLastCommit, "")
	commitChanged := commit != "" && commit != "unknown" && last != "" && last != commit
	lastVersion := get(keyUpdateLastVersion, "")
	versionChanged := lastVersion != "" && lastVersion != pdh.Version()
	remember := func() {
		if settingsOK && commit != "" && commit != "unknown" && commit != last {
			_ = h.setAppSetting(ctx, keyUpdateLastCommit, commit)
		}
		if settingsOK && lastVersion != pdh.Version() {
			_ = h.setAppSetting(ctx, keyUpdateLastVersion, pdh.Version())
		}
	}
	if len(pending) == 0 && !commitChanged && !versionChanged {
		remember()
		return nil
	}
	if get(keyBackupOnUpdate, "1") != "1" {
		lg.Info().Strs("migrationen", pending).Msg("update erkannt – automatische sicherung ist ausgeschaltet")
		remember()
		return nil
	}
	reason := "neue Programmversion"
	switch {
	case versionChanged && commitChanged:
		reason = fmt.Sprintf("Update %s → %s (%s → %s)", lastVersion, pdh.Version(), shortCommit(last), shortCommit(commit))
	case versionChanged:
		reason = fmt.Sprintf("Update %s → %s", lastVersion, pdh.Version())
	case commitChanged:
		reason = fmt.Sprintf("Update %s → %s", shortCommit(last), shortCommit(commit))
	}
	if len(pending) > 0 {
		reason += fmt.Sprintf(", %d Datenbank-Änderung(en)", len(pending))
	}
	lg.Info().Str("grund", reason).Msg("update erkannt – erstelle vollsicherung vor dem update")
	comps := []string{backupCompDatabase, backupCompUploads, backupCompChat}
	backupMu.Lock()
	defer backupMu.Unlock()
	start := time.Now()
	if tableExists(ctx, pool, "backup_runs") {
		runID, name, err := h.createBackup(ctx, comps, "update", "", "")
		if err != nil {
			lg.Error().Err(err).Msg("vollsicherung vor dem update fehlgeschlagen")
			return fmt.Errorf("Vollsicherung vor dem Update fehlgeschlagen: %w", err)
		}
		_, _ = pool.Exec(ctx, `UPDATE backup_runs SET message = $2 WHERE id = $1::uuid`, runID, "Automatisch vor dem Update ("+reason+")")
		h.pruneUpdateBackups(ctx, atoiDefault(get(keyBackupOnUpdateKeep, "5"), 5))
		lg.Info().Str("datei", name).Dur("dauer", time.Since(start)).Msg("vollsicherung vor dem update erstellt")
	} else {
		// Erstes Update auf eine Version mit Datensicherung: noch kein
		// Protokoll - Sicherung trotzdem als Datei anlegen.
		if err := os.MkdirAll(backupDir(), 0o750); err != nil {
			return err
		}
		name := fmt.Sprintf("pdh-backup-%s-update.zip", time.Now().Format("20060102-150405"))
		if _, err := h.writeBackup(ctx, filepath.Join(backupDir(), name), comps, "update", ""); err != nil {
			lg.Error().Err(err).Msg("vollsicherung vor dem update fehlgeschlagen")
			return fmt.Errorf("Vollsicherung vor dem Update fehlgeschlagen: %w", err)
		}
		lg.Info().Str("datei", name).Dur("dauer", time.Since(start)).Msg("vollsicherung vor dem update erstellt (ohne protokolleintrag)")
	}
	remember()
	return nil
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && n > 0 {
		return n
	}
	return def
}

func tableExists(ctx context.Context, pool *pgxpool.Pool, table string) bool {
	var ok bool
	_ = pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, "public."+table).Scan(&ok)
	return ok
}

// pruneUpdateBackups behaelt nur die neuesten keep Update-Sicherungen.
func (h *Handler) pruneUpdateBackups(ctx context.Context, keep int) {
	rows, err := h.db.Query(ctx, `
		SELECT id::text, file_name FROM backup_runs WHERE kind = 'update' AND status = 'ok'
		 ORDER BY started_at DESC OFFSET $1`, keep)
	if err != nil {
		return
	}
	type old struct{ id, name string }
	var olds []old
	for rows.Next() {
		var o old
		if rows.Scan(&o.id, &o.name) == nil {
			olds = append(olds, o)
		}
	}
	rows.Close()
	for _, o := range olds {
		if p, err := safeBackupPath(o.name); err == nil {
			_ = os.Remove(p)
		}
		_, _ = h.db.Exec(ctx, `DELETE FROM backup_runs WHERE id = $1::uuid`, o.id)
	}
}

// BackupUpdateSettingsWeb: POST /admin/backup/update-settings
func (h *Handler) BackupUpdateSettingsWeb(w http.ResponseWriter, r *http.Request) {
	if !h.canBackup(r) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return
	}
	on := "0"
	if r.FormValue("enabled") == "1" {
		on = "1"
	}
	keep := atoiDefault(r.FormValue("keep"), 5)
	if keep > 50 {
		keep = 50
	}
	err := h.setAppSetting(r.Context(), keyBackupOnUpdate, on)
	if err == nil {
		err = h.setAppSetting(r.Context(), keyBackupOnUpdateKeep, strconv.Itoa(keep))
	}
	backupRedirect(w, r, "schedules", "Einstellung für Updates gespeichert.", err)
}

// backupFileName: Dateiname aus Ortszeit und Art, eindeutig im Ordner. Im
// Herbst gibt es 02:xx zweimal – eine zweite Sicherung derselben Wandsekunde
// bekommt „-2“, „-3“ … statt die erste zu überschreiben (sonst zeigten zwei
// Läufe auf eine Datei, und das Aufräumen löschte sie für beide).
func backupFileName(dir, kind string, now time.Time) string {
	base := fmt.Sprintf("pdh-backup-%s-%s", now.Format("20060102-150405"), kind)
	name := base + ".zip"
	for i := 2; backupNameTaken(filepath.Join(dir, name)); i++ {
		name = fmt.Sprintf("%s-%d.zip", base, i)
	}
	return name
}

func backupNameTaken(path string) bool {
	for _, p := range []string{path, path + ".part"} {
		if _, err := os.Lstat(p); err == nil || !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

// backupStartedRecently: wurde der Zeitplan in den letzten gap gestartet?
// Bei einem Datenbankfehler false – lieber einmal zu viel sichern als gar nicht.
func (h *Handler) backupStartedRecently(ctx context.Context, scheduleID string, gap time.Duration) bool {
	var recent bool
	err := h.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM backup_runs WHERE schedule_id = $1::uuid AND started_at > NOW() - make_interval(secs => $2))`,
		scheduleID, gap.Seconds()).Scan(&recent)
	return err == nil && recent
}

// backupCronStarts: letzter Start je Zeitplan durch cron (nur im Speicher, nach
// einem Neustart deckt backupStartedRecently das ab).
var backupCronStarts = struct {
	sync.Mutex
	at map[string]time.Time
}{at: map[string]time.Time{}}

// backupCronClaim: true, wenn der Zeitplan jetzt laufen darf, und merkt den
// Start. now.Sub nutzt die monotone Uhr – die Zeitumstellung zählt nicht.
func backupCronClaim(scheduleID string, now time.Time) bool {
	backupCronStarts.Lock()
	defer backupCronStarts.Unlock()
	if last, ok := backupCronStarts.at[scheduleID]; ok && now.Sub(last) < backupCronMinGap {
		return false
	}
	backupCronStarts.at[scheduleID] = now
	return true
}
