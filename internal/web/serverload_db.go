package web

// Datenbankwerte der Serverauslastung. Nur lesen: das PDH ändert an der Datenbank nichts. Keine
// Zugangsdaten oder Verbindungszeichenfolgen; Abfragetexte nur ohne Werte.

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
	"unicode"

	"pdh/internal/core/sysload"
)

// loadDBCounters: Vorwert der Trefferquote.
type loadDBCounters struct{ hit, read int64 }

// loadDBState: die laufend gemessenen Werte.
type loadDBState struct {
	Conn, MaxConn, Blocked int
	Hit, Read, Size        int64
	XactAge                float64 // Sekunden
	// Leserechte der Datenbankrolle (beide stecken in pg_monitor)
	Stats, Settings bool
	Role            string
}

func (s loadDBState) connPct() float64 {
	if s.MaxConn == 0 {
		return 0
	}
	return float64(s.Conn) / float64(s.MaxConn) * 100
}

func (h *Handler) loadDBState(ctx context.Context) (s loadDBState, err error) {
	err = h.db.QueryRow(ctx, `SELECT
		(SELECT COALESCE(sum(numbackends), 0)::int FROM pg_stat_database),
		current_setting('max_connections')::int,
		(SELECT count(*)::int FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'),
		(SELECT blks_hit FROM pg_stat_database WHERE datname = current_database()),
		(SELECT blks_read FROM pg_stat_database WHERE datname = current_database()),
		(SELECT COALESCE(EXTRACT(EPOCH FROM max(now() - xact_start)), 0)::float8 FROM pg_stat_activity
		  WHERE datname = current_database() AND pid <> pg_backend_pid()),
		pg_has_role(current_user, 'pg_read_all_stats', 'USAGE'), pg_has_role(current_user, 'pg_read_all_settings', 'USAGE'), current_user`).
		Scan(&s.Conn, &s.MaxConn, &s.Blocked, &s.Hit, &s.Read, &s.XactAge, &s.Stats, &s.Settings, &s.Role)
	return s, err
}

// loadDBMetrics: die Werte jedes Laufs. Ohne pg_read_all_stats verbirgt die Datenbank Sperren und
// Transaktionen anderer Rollen – dann gibt es dafür keinen Wert statt einer falschen 0.
func loadDBMetrics(s loadDBState) []sysload.Metric {
	m := []sysload.Metric{{Key: "db.conn_pct", Value: s.connPct()}, {Key: "db.conn", Value: float64(s.Conn)}}
	if s.Stats {
		m = append(m, sysload.Metric{Key: "db.blocked", Value: float64(s.Blocked)}, sysload.Metric{Key: "db.xact_age", Value: s.XactAge})
	}
	return m
}

// loadStoreDB: Werte der Datenbank (Größe stündlich) ablegen und die Verbindungen prüfen.
func (h *Handler) loadStoreDB(ctx context.Context, now time.Time) error {
	s, err := h.loadDBState(ctx)
	if err != nil {
		return err
	}
	m := loadDBMetrics(s)
	l := &h.srvLoad
	l.mu.Lock()
	prev, sizeDue := l.dbPrev, now.Sub(l.sizeAt) >= time.Hour
	l.dbPrev = loadDBCounters{s.Hit, s.Read}
	l.mu.Unlock()
	// Trefferquote seit dem letzten Lauf; nach einem Zurücksetzen der Statistik fällt sie einmal aus
	if dh, dr := s.Hit-prev.hit, s.Read-prev.read; prev != (loadDBCounters{}) && dh >= 0 && dr >= 0 && dh+dr > 0 {
		m = append(m, sysload.Metric{Key: "db.cache_hit", Value: float64(dh) / float64(dh+dr) * 100})
	}
	if sizeDue {
		var size int64
		if err := h.db.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&size); err != nil {
			h.loadWarn(err, "größe der datenbank nicht lesbar") // die übrigen Werte zählen trotzdem
		} else {
			m = append(m, sysload.Metric{Key: "db.size", Value: float64(size)})
		}
		l.mu.Lock()
		l.sizeAt = now
		l.mu.Unlock()
	}
	if _, err := h.db.Exec(ctx, `INSERT INTO server_load_node (node, host, at, sample) VALUES ($1, '', $2, '{}')
		ON CONFLICT (node) DO UPDATE SET at = EXCLUDED.at`, loadDBNode, now); err != nil {
		return err
	}
	if err := loadStoreMetrics(ctx, h.db, loadDBNode, m, now); err != nil {
		return err
	}
	return h.loadCheckAlerts(ctx, loadDBNode, "", []loadValue{{"db", "Datenbank-Verbindungen", s.connPct()}}, now)
}

type loadDBTable struct{ Name, Size string }

type loadDBQuery struct {
	Text  string
	Calls int64
	Mean  string
}

// loadDBInfo: Anzeige der Datenbankseite (jetzt abgefragt, mit Zeitgrenze).
type loadDBInfo struct {
	Size           string
	Bytes          int64
	Conn, MaxConn  int
	Level          string
	ConnPct        string
	CacheHit       string
	XactAge        string
	Blocked        string
	Grant          string // Befehl für fehlende Leserechte, "" = nichts fehlt
	Tables         []loadDBTable
	Statements     bool
	StatementsHint string
	Command        string
	Queries        []loadDBQuery
	Err            bool
}

func (h *Handler) loadDBInfo(ctx context.Context) loadDBInfo {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var d loadDBInfo
	s, err := h.loadDBState(ctx)
	if err != nil {
		h.loadWarn(err, "datenbankwerte nicht lesbar")
		d.Err = true
		return d
	}
	d.Size = "nicht verfügbar"
	if err := h.db.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&d.Bytes); err != nil {
		h.loadWarn(err, "größe der datenbank nicht lesbar")
	} else {
		d.Size = humanSize(d.Bytes)
	}
	d.Conn, d.MaxConn, d.Blocked = s.Conn, s.MaxConn, fmt.Sprint(s.Blocked)
	d.ConnPct = fmt.Sprintf("%.0f %%", s.connPct())
	if r, ok := loadRule(h.loadRules(ctx), "db"); ok {
		d.Level = r.Level(s.connPct())
	}
	if s.Hit+s.Read > 0 {
		d.CacheHit = fmt.Sprintf("%.1f %%", float64(s.Hit)/float64(s.Hit+s.Read)*100)
	}
	d.XactAge = loadDuration(s.XactAge)
	if !s.Stats {
		d.Blocked, d.XactAge = "nicht verfügbar", "nicht verfügbar"
	}
	if !s.Stats || !s.Settings {
		d.Grant = loadGrantCommand(s.Role)
	}

	d.Tables = h.loadTableRanking(ctx)
	h.loadStatements(ctx, &d)
	return d
}

// Die Rangliste liest die Größe jeder Tabelle: höchstens alle zehn Minuten.
const loadTablesAge = 10 * time.Minute

func (h *Handler) loadTableRanking(ctx context.Context) []loadDBTable {
	l := &h.srvLoad
	l.mu.Lock()
	defer l.mu.Unlock() // gleichzeitige Aufrufe warten, statt selbst zu rechnen
	if len(l.tables) > 0 && time.Since(l.tablesAt) < loadTablesAge {
		return l.tables
	}
	var out []loadDBTable
	rows, err := h.db.Query(ctx, `SELECT CASE WHEN n.nspname = 'public' THEN '' ELSE n.nspname || '.' END || c.relname,
		pg_total_relation_size(c.oid) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r','m') AND n.nspname NOT IN ('pg_catalog', 'information_schema') ORDER BY 2 DESC LIMIT 10`)
	if err == nil {
		for rows.Next() {
			var t loadDBTable
			var size int64
			if rows.Scan(&t.Name, &size) == nil {
				t.Size = humanSize(size)
				out = append(out, t)
			}
		}
		rows.Close()
		err = rows.Err()
	}
	if err != nil {
		h.loadWarn(err, "tabellengrößen nicht lesbar")
		return l.tables
	}
	l.tables, l.tablesAt = out, time.Now()
	return out
}

// loadStatements: langsamste Abfragen, nur wenn pg_stat_statements läuft – sonst der Befehl zum Einrichten.
func (h *Handler) loadStatements(ctx context.Context, d *loadDBInfo) {
	var installed bool
	var dbName string
	if h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'pg_stat_statements'), current_database()`).
		Scan(&installed, &dbName) != nil {
		return
	}
	if installed {
		rows, err := h.db.Query(ctx, `SELECT query, calls, mean_exec_time FROM pg_stat_statements
			WHERE dbid = (SELECT oid FROM pg_database WHERE datname = current_database())
			  AND userid = (SELECT oid FROM pg_roles WHERE rolname = current_user)
			ORDER BY mean_exec_time DESC LIMIT 100`)
		if err == nil {
			for rows.Next() {
				var q loadDBQuery
				var mean float64
				if rows.Scan(&q.Text, &q.Calls, &mean) != nil || !loadShowQuery(q.Text) || len(d.Queries) >= 10 {
					continue
				}
				q.Text, q.Mean = loadNormalizeQuery(q.Text), fmt.Sprintf("%.1f ms", mean)
				d.Queries = append(d.Queries, q)
			}
			rows.Close()
			err = rows.Err()
		}
		if err == nil {
			d.Statements = true
			return
		}
		d.Queries = nil
	}
	d.StatementsHint = "Langsame Abfragen zeigt das PDH erst, wenn die Erweiterung pg_stat_statements eingerichtet ist. Der Befehl startet die Datenbank neu und ersetzt eine vorhandene Liste in shared_preload_libraries. Im Verbund mit zwei Servern die ersten beiden Befehle auf beiden Servern ausführen, den dritten nur am aktiven."
	d.Command = loadStatementsCommand(dbName)
}

// loadStatementsCommand: der Datenbankname ist für die Shell in Hochkommas gesetzt.
func loadStatementsCommand(dbName string) string {
	quoted := "'" + strings.ReplaceAll(dbName, "'", `'\''`) + "'"
	return `sudo -u postgres psql -c "ALTER SYSTEM SET shared_preload_libraries = 'pg_stat_statements'"` + "\n" +
		"sudo systemctl restart postgresql\n" +
		`sudo -u postgres psql -d ` + quoted + ` -c "CREATE EXTENSION IF NOT EXISTS pg_stat_statements"`
}

// loadGrantCommand: nur zum Anzeigen, das PDH führt ihn nicht aus. Rolle als SQL-Bezeichner und für die
// Shell in Hochkommas gesetzt.
func loadGrantCommand(role string) string {
	sql := `GRANT pg_monitor TO "` + strings.ReplaceAll(role, `"`, `""`) + `"`
	return `sudo -u postgres psql -c '` + strings.ReplaceAll(sql, "'", `'\''`) + `'`
}

// loadLocalAddr: läuft die Datenbank auf diesem Rechner? "" = Unix-Socket.
func loadLocalAddr(addr string) bool {
	if addr == "" {
		return true
	}
	ip := net.ParseIP(addr)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	own, _ := net.InterfaceAddrs()
	for _, a := range own {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

// loadDiskOf: Laufwerk eines Ordners; ohne bekannten Ordner oder bei entfernter Datenbank keines.
func loadDiskOf(dir string, local bool, disks []sysload.Disk) (sysload.Disk, bool) {
	var best sysload.Disk
	found := false
	if dir == "" || !local {
		return best, false
	}
	for _, d := range disks {
		under := d.Mount == "/" || dir == d.Mount || strings.HasPrefix(dir, d.Mount+"/")
		if under && d.Total > 0 && len(d.Mount) > len(best.Mount) {
			best, found = d, true
		}
	}
	return best, found
}

// loadShowQuery: nur Datenabfragen. Verwaltungsbefehle normalisiert die Datenbank nicht (Kennwörter).
func loadShowQuery(q string) bool {
	f := strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) })
	if len(f) == 0 {
		return false
	}
	switch strings.ToLower(f[0]) {
	case "select", "insert", "update", "delete", "with":
		return true
	}
	return false
}

// loadNormalizeQuery: Kommentare weg, Zeichenketten und Zahlen durch „?“ ersetzt (zusätzlich zur
// Normalisierung von pg_stat_statements, die nicht alles erfasst).
func loadNormalizeQuery(q string) string {
	in := []rune(q)
	var out strings.Builder
	ident := func(r rune) bool { return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	at := func(i int) rune {
		if i >= 0 && i < len(in) {
			return in[i]
		}
		return 0
	}
	for i := 0; i < len(in); i++ {
		c := in[i]
		switch {
		case c == '-' && at(i+1) == '-':
			for i < len(in) && in[i] != '\n' {
				i++
			}
			out.WriteRune(' ')
		case c == '/' && at(i+1) == '*':
			depth := 0
			for ; i < len(in); i++ {
				if in[i] == '/' && at(i+1) == '*' {
					depth++
					i++
				} else if in[i] == '*' && at(i+1) == '/' {
					i++
					if depth--; depth == 0 {
						break
					}
				}
			}
			out.WriteRune(' ')
		case c == '\'':
			escaped := (at(i-1) == 'e' || at(i-1) == 'E') && !ident(at(i-2))
			if escaped {
				s := strings.TrimRight(out.String(), "eE")
				out.Reset()
				out.WriteString(s)
			}
			for i++; i < len(in); i++ {
				if escaped && in[i] == '\\' {
					i++
				} else if in[i] == '\'' {
					if at(i+1) != '\'' {
						break
					}
					i++
				}
			}
			out.WriteRune('?')
		case c == '$' && !ident(at(i-1)):
			j := i + 1
			for j < len(in) && in[j] != '$' && ident(in[j]) && !(j == i+1 && unicode.IsDigit(in[j])) {
				j++
			}
			if at(j) != '$' { // Platzhalter $1
				out.WriteRune(c)
				for unicode.IsDigit(at(i + 1)) {
					i++
					out.WriteRune(in[i])
				}
				continue
			}
			tag := string(in[i : j+1])
			rest := string(in[j+1:])
			end := strings.Index(rest, tag)
			if end < 0 {
				i = len(in)
			} else {
				i = j + len([]rune(rest[:end])) + len([]rune(tag))
			}
			out.WriteRune('?')
		case unicode.IsDigit(c) && !ident(at(i-1)):
			for i+1 < len(in) && (ident(in[i+1]) || in[i+1] == '.') {
				i++
			}
			out.WriteRune('?')
		default:
			out.WriteRune(c)
		}
	}
	s := []rune(strings.Join(strings.Fields(out.String()), " "))
	if len(s) > 500 {
		s = append(s[:500], '…')
	}
	return string(s)
}

// loadDuration: Sekunden lesbar.
func loadDuration(sec float64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d d %d h", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	}
	return fmt.Sprintf("%d s", int(d.Seconds()))
}
