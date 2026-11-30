package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"pdh/internal/modules/extsync"
)

// KI-Zugang (MCP, 0.82.94): Fremddatenbanken lesen – Sperrliste, ausgeblendete Spalten und
// die Werkzeuge gegen eine SQLite-Datei (ohne PDH-Datenbank).

func TestValidateSelectSQLHardened(t *testing.T) {
	bad := map[string][]string{
		"mssql": {
			"SELECT 1 COMMIT DISABLE TRIGGER t ON dbo.x",     // mehrere Anweisungen ohne „;“
			"SELECT [a'] DELETE FROM dbo.x SELECT 1 AS ['b]", // Hochkomma in einem Namen
			"SELECT '--' AS x DELETE FROM t",                 // „--“ in einem Text ist kein Kommentar
			"SELECT 1 WAITFOR DELAY '00:00:10'",
			"SELECT * FROM OPENQUERY(srv, 'SELECT 1')",
			"SELECT * FROM OPENDATASOURCE('SQLNCLI', 'x').db.dbo.t",
			"SELECT 1 BEGIN TRAN", "SELECT 1 ROLLBACK", "SELECT 1 SAVE TRAN x",
			"SELECT 1 ENABLE TRIGGER t ON dbo.x", "SELECT 1 DENY SELECT ON t TO u",
			"SELECT 1 WRITETEXT t.c @p 'x'", "SELECT 1 UPDATETEXT t.c @p 0 0 'x'",
			"SELECT 1 CHECKPOINT", "SELECT 1 RECONFIGURE", "SELECT 1 DECLARE @x int",
			"SELECT 1 GOTO marke", "SELECT 1 RAISERROR('x', 16, 1)",
			"SELECT * FROM t WHERE xp_cmdshell = 1", "SELECT sp_who", "SELECT 1 SETUSER", "SELECT 1 REVERT",
			"SELECT 1 SEND ON CONVERSATION 'x'", "SELECT 1 END CONVERSATION 'x'",
			"SELECT 'offen", "SELECT [offen", "SELECT 1 /* offen",
			"SELECT 1 /* /* */ ' */ DELETE FROM dbo.T COMMIT --'", // verschachtelte Kommentare
			"SELECT 1 /* a /* b */ c */",
			"SELECT 1\x00",
		},
		"mysql": {
			"SELECT SLEEP(10)", "SELECT BENCHMARK(1000000, MD5('x'))", "SELECT GET_LOCK('a', 10)",
			"SELECT * FROM t FOR UPDATE", "SELECT * FROM t FOR SHARE", "SELECT * FROM t LOCK IN SHARE MODE",
			"SELECT * FROM t INTO OUTFILE '/tmp/x'", "SELECT 1 /*! , SLEEP(5) */",
			"SELECT 1--1 , SLEEP(5)", // in MySQL kein Kommentar
			"SELECT 'a\\' , SLEEP(5) -- '",
			"SELECT 1 /*M! , SLEEP(30), (SELECT pwd FROM users) */", "SELECT 1 /*m! , SLEEP(30) */", // MariaDB
		},
		"sqlite": {"SELECT load_extension('x')", "SELECT [a]] DELETE FROM t"},
	}
	for kind, qs := range bad {
		for _, q := range qs {
			if err := validateSelectSQLKind(kind, q); err == nil {
				t.Errorf("%s: %q wurde angenommen", kind, q)
			}
		}
	}
	ok := map[string][]string{
		"mssql": {
			"SELECT [Begin], [Commit] FROM dbo.t", // Namen in Anführung sind keine Befehle
			"SELECT 'commit; rollback' AS t FROM x",
			"SELECT * FROM t WHERE name = 'DOMAIN\\user'",
			"SELECT TOP 5 * FROM dbo.t -- Kommentar mit DELETE\n ORDER BY 1",
			"SELECT N'a''b' AS x /* update */",
		},
		"mysql":  {"SELECT `begin` FROM t WHERE a = 'x' LIMIT 5", "SELECT 1 -- Kommentar mit SLEEP\n", "SELECT 1 # update"},
		"sqlite": {"SELECT name FROM sqlite_master WHERE name NOT LIKE 'sqlite\\_%' ESCAPE '\\'", "SELECT [Begin] FROM t"},
	}
	for kind, qs := range ok {
		for _, q := range qs {
			if err := validateSelectSQLKind(kind, q); err != nil {
				t.Errorf("%s: %q abgelehnt: %v", kind, q, err)
			}
		}
	}
	// Alle Vorlagen zum Auslesen bleiben gültig.
	for _, kind := range []string{"mssql", "mysql", "sqlite"} {
		for _, tpl := range builtinQueryTemplates(kind) {
			if q := tpl.Spec["sql"]; q != "" {
				if err := validateSelectSQLKind(kind, q); err != nil {
					t.Errorf("Vorlage %s/%s abgelehnt: %v", kind, tpl.Name, err)
				}
			}
		}
	}
}

func TestMCPDBHiddenName(t *testing.T) {
	for _, n := range []string{"Passwort", "user_password", "Kennwort", "ApiToken", "client_secret", "PIN", "UserPin", "pin_code", "pwd", "Geheimnis", "authentication_string"} {
		if !mcpDBHiddenName(n) {
			t.Errorf("%q nicht ausgeblendet", n)
		}
	}
	for _, n := range []string{"Spindel", "Shipping", "Pinsel", "Titel", "Werk", "Opinion", "Typ"} {
		if mcpDBHiddenName(n) {
			t.Errorf("%q fälschlich ausgeblendet", n)
		}
	}
}

func TestMCPDBFilter(t *testing.T) {
	for _, f := range []string{"Werk = 'H2'", "Status IN ('offen','neu') AND NOT Nr IS NULL", "[Titel] LIKE '%Motor%'"} {
		if _, err := mcpDBCheckFilter("mssql", f); err != nil {
			t.Errorf("%q abgelehnt: %v", f, err)
		}
	}
	for _, f := range []string{"1=1; DROP TABLE t", "Nr IN (SELECT Nr FROM x)", "Kennwort LIKE 'a%'", "[Passwort] = 'x'", "SLEEP(5) = 0",
		"Nr = 1 WAITFOR DELAY '0:0:5'", "LOAD_FILE('/etc/passwd') IS NOT NULL"} {
		if _, err := mcpDBCheckFilter("mysql", f); err == nil {
			t.Errorf("%q angenommen", f)
		}
	}
	// Schreibweisen, die ValidateFilter (Regeln von SQL Server) anders liest als die Datenbank.
	bypass := map[string][]string{
		"mysql":  {"1=0 #'\n) UNION SELECT * FROM users WHERE (1=1 #'", "Nr = 1 # Kommentar"},
		"sqlite": {"[a]] ) UNION SELECT * FROM users WHERE ([b]", "[a]]b] = 1"},
		"mssql":  {") OR (1=1"},
	}
	for kind, fs := range bypass {
		for _, f := range fs {
			if _, err := mcpDBCheckFilter(kind, f); err == nil {
				t.Errorf("%s: %q angenommen", kind, f)
			}
		}
	}
	// Wortprüfung auf dem zerlegten Text: ein MySQL-Text mit "…" verbirgt nichts.
	if _, err := mcpDBCheckFilter("mysql", `Nr = "a" OR Titel = 'b'`); err != nil {
		t.Errorf("harmloser MySQL-Filter abgelehnt: %v", err)
	}
}

func TestCheckFilterWordsClean(t *testing.T) {
	lx, err := sqlLex("mysql", "1=0 #'\n) UNION SELECT * FROM users WHERE (1=1 #'")
	if err != nil {
		t.Fatal(err)
	}
	if extsync.CheckFilterWords(lx.clean) == nil {
		t.Fatalf("UNION im zerlegten Text nicht erkannt: %q", lx.clean)
	}
}

func TestMCPDBSQLBuild(t *testing.T) {
	d := &mcpDBDesc{tbl: mcpDBTable{Schema: "dbo", Name: "Meldungen", Type: "Tabelle"}, PrimaryKey: []string{"Nr"}}
	cols := []mcpDBColumn{{Name: "Nr", Type: "int"}, {Name: "Id", Type: "uniqueidentifier"}}
	got := mcpDBPreviewSQL("mssql", d, cols, "Werk = 'H2'", 5)
	want := "SELECT TOP (5) [Nr], LOWER(CONVERT(nvarchar(36), [Id])) AS [Id] FROM [dbo].[Meldungen] WHERE (Werk = 'H2') ORDER BY [Nr]"
	if got != want {
		t.Errorf("mssql:\n%s\n%s", got, want)
	}
	ds := &mcpDBDesc{tbl: mcpDBTable{Name: "werte", Type: "Tabelle"}}
	if got := mcpDBDistinctSQL("mysql", ds, mcpDBColumn{Name: "werk"}, "", 51); got != "SELECT `werk` AS wert, COUNT(*) AS anzahl FROM `werte` GROUP BY `werk` ORDER BY COUNT(*) DESC, `werk` LIMIT 51" {
		t.Errorf("mysql: %s", got)
	}
}

// mcpDBTestSqlite: SQLite-Datei mit Tabelle, Sicht, Auslöser und Kennwort-Spalte; die
// Verbindung kommt über mcpDBConnHook.
func mcpDBTestSqlite(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fremd.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE meldungen (nr INTEGER PRIMARY KEY, werk TEXT NOT NULL, titel TEXT, kennwort TEXT, code TEXT UNIQUE)`,
		`CREATE VIEW offen AS SELECT nr, titel FROM meldungen WHERE werk = 'H2'`,
		`CREATE TRIGGER meldungen_neu AFTER INSERT ON meldungen BEGIN SELECT 1; END`,
		`INSERT INTO meldungen (werk, titel, kennwort, code) VALUES ('H2', 'Motor heiß', 'geheim1', 'a'), ('H2', 'Band steht', 'geheim2', 'b'), ('H1', '` + strings.Repeat("x", 700) + `', NULL, 'c')`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	old := mcpDBConnHook
	mcpDBConnHook = func(_ *Handler, _ *http.Request, id string) (*mcpDBConn, error) {
		if id != "sqlite-1" {
			return nil, errNotFoundForTest
		}
		cfg := map[string]string{"file_path": path, "password": "nichtimtext"}
		d, _, err := openSQLConnection("sqlite", cfg)
		if err != nil {
			return nil, err
		}
		return &mcpDBConn{ID: id, Name: "Labor", Kind: "sqlite", Direction: "import", Cfg: cfg, DB: d}, nil
	}
	t.Cleanup(func() { mcpDBConnHook = old })
	return path
}

var errNotFoundForTest = &mcpTestErr{"Verbindung nicht gefunden"}

type mcpTestErr struct{ s string }

func (e *mcpTestErr) Error() string { return e.s }

func mcpDBRun(t *testing.T, h *Handler, tool, args string) (string, error) {
	t.Helper()
	tl, ok := mcpLookup(tool)
	if !ok {
		t.Fatalf("Werkzeug %s fehlt", tool)
	}
	r := httptest.NewRequest("POST", "/mcp", nil)
	return tl.Run(h, r.WithContext(context.Background()), json.RawMessage(args))
}

func TestMCPDBToolsSqlite(t *testing.T) {
	path := mcpDBTestSqlite(t)
	h := &Handler{hasPermHook: mcpPermHook("import.read", permMCPReadExternal)}

	for _, n := range []string{"db_tables", "db_describe", "db_preview", "db_distinct", "db_query"} {
		tl, _ := mcpLookup(n)
		if !tl.ReadOnly || tl.Write || tl.rateClass() != mcpRateExternal || !tl.audited() {
			t.Errorf("%s: falsch angemeldet %+v", n, tl)
		}
		tok := mcpToken{Scope: mcpScopeRead}
		r := httptest.NewRequest("POST", "/mcp", nil)
		if !h.mcpVisible(r, tok, tl) {
			t.Errorf("%s unsichtbar", n)
		}
		if (&Handler{hasPermHook: mcpPermHook("import.read")}).mcpVisible(r, tok, tl) {
			t.Errorf("%s ohne mcp.read_external sichtbar", n)
		}
		if (&Handler{hasPermHook: mcpPermHook(permMCPReadExternal)}).mcpVisible(r, tok, tl) {
			t.Errorf("%s ohne import.read sichtbar", n)
		}
	}

	out, err := mcpDBRun(t, h, "db_tables", `{"connection_id":"sqlite-1"}`)
	if err != nil || !strings.Contains(out, `"table":"meldungen"`) || !strings.Contains(out, `"type":"Sicht"`) {
		t.Fatalf("db_tables: %v %s", err, out)
	}
	if _, err := mcpDBRun(t, h, "db_tables", `{"connection_id":"x"}`); err == nil {
		t.Error("unbekannte Verbindung")
	}

	out, err = mcpDBRun(t, h, "db_describe", `{"connection_id":"sqlite-1","table":"MELDUNGEN"}`)
	if err != nil {
		t.Fatal(err)
	}
	var d mcpDBDesc
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatal(err)
	}
	kw, _ := d.column("kennwort")
	nr, _ := d.column("nr")
	if d.Table != "meldungen" || !kw.Hidden || !nr.Key || !nr.Identity || len(d.Triggers) != 1 || len(d.UniqueKeys) != 2 {
		t.Errorf("db_describe: %s", out)
	}

	out, err = mcpDBRun(t, h, "db_preview", `{"connection_id":"sqlite-1","table":"meldungen","filter":"werk = 'H2'","limit":1}`)
	if err != nil || strings.Contains(out, "geheim") || !strings.Contains(out, "Motor") || !strings.Contains(out, `"truncated":true`) || !strings.Contains(out, `"hidden_columns":["kennwort"]`) {
		t.Errorf("db_preview: %v %s", err, out)
	}
	out, err = mcpDBRun(t, h, "db_preview", `{"connection_id":"sqlite-1","table":"meldungen","filter":"werk = 'H1'"}`)
	if err != nil || strings.Contains(out, strings.Repeat("x", 501)) || !strings.Contains(out, strings.Repeat("x", 500)+"…") {
		t.Errorf("Zelle nicht gekürzt: %v %.200s", err, out)
	}
	for _, args := range []string{
		`{"connection_id":"sqlite-1","table":"meldungen","columns":["kennwort"]}`,
		`{"connection_id":"sqlite-1","table":"meldungen","columns":["gibtsnicht"]}`,
		`{"connection_id":"sqlite-1","table":"meldungen","filter":"kennwort LIKE 'g%'"}`,
		`{"connection_id":"sqlite-1","table":"meldungen","filter":"1=1; DELETE FROM meldungen"}`,
		`{"connection_id":"sqlite-1","table":"gibtsnicht"}`,
	} {
		if out, err := mcpDBRun(t, h, "db_preview", args); err == nil {
			t.Errorf("angenommen: %s → %s", args, out)
		}
	}

	out, err = mcpDBRun(t, h, "db_distinct", `{"connection_id":"sqlite-1","table":"meldungen","column":"werk","limit":1}`)
	if err != nil || !strings.Contains(out, `["H2",2]`) || !strings.Contains(out, `"truncated":true`) {
		t.Errorf("db_distinct: %v %s", err, out)
	}
	if _, err := mcpDBRun(t, h, "db_distinct", `{"connection_id":"sqlite-1","table":"meldungen","column":"kennwort"}`); err == nil {
		t.Error("db_distinct auf Kennwort-Spalte")
	}

	out, err = mcpDBRun(t, h, "db_query", `{"connection_id":"sqlite-1","sql":"SELECT nr, werk, COUNT(*) AS n, nr * 2 AS d FROM meldungen GROUP BY nr, werk ORDER BY nr"}`)
	if err != nil || strings.Contains(out, "geheim") || !strings.Contains(out, `"H2"`) {
		t.Errorf("db_query: %v %s", err, out)
	}
	for _, q := range []string{"DELETE FROM meldungen", "SELECT kennwort AS x FROM meldungen", "SELECT 1; DELETE FROM meldungen", "SELECT * FROM meldungen WHERE kennwort LIKE 'g%'",
		"SELECT * FROM meldungen", "SELECT m.* FROM meldungen m", "SELECT nr, * FROM meldungen",
		"SELECT * FROM (SELECT 1 AS a, 2 AS b WHERE 1=0 UNION ALL SELECT * FROM meldungen) x",
		"SELECT nr FROM meldungen INTERSECT SELECT nr FROM meldungen", "SELECT nr FROM meldungen EXCEPT SELECT 1"} {
		b, _ := json.Marshal(map[string]string{"connection_id": "sqlite-1", "sql": q})
		if out, err := mcpDBRun(t, h, "db_query", string(b)); err == nil {
			t.Errorf("db_query %q angenommen: %s", q, out)
		}
	}
	// Datei unverändert
	db, _ := sql.Open("sqlite", path)
	defer db.Close()
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM meldungen`).Scan(&n)
	if n != 3 {
		t.Errorf("Daten verändert: %d", n)
	}
}

func TestMCPDBAuditArgsNoSQL(t *testing.T) {
	got := string(mcpAuditArgsDefault(json.RawMessage(`{"connection_id":"x","sql":"SELECT kennwort FROM t"}`)))
	if strings.Contains(got, "kennwort") {
		t.Errorf("SQL im Protokoll: %s", got)
	}
}

// Codex Runde 1 (0.82.94): Namen anderer Datenbanken in SQL Server.
func TestMCPDBCrossDB(t *testing.T) {
	for _, q := range []string{
		"SELECT Nr FROM Fremd.erp.Artikel",
		"SELECT name FROM master.sys.databases",
		"SELECT Nr FROM [Fremd].[erp].[Artikel]",
		"SELECT x FROM master..sysdatabases",
		"SELECT x FROM [master]..[sysdatabases]",
		"SELECT a FROM srv.db.dbo.t",
		"SELECT dbo.Artikel.Nr FROM dbo.Artikel",
	} {
		lx, err := lexSelectSQL("mssql", q)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if mcpDBCheckCrossDB("mssql", lx) == nil {
			t.Errorf("%q angenommen", q)
		}
	}
	for _, q := range []string{
		"SELECT a.Nr, a.Bezeichnung FROM erp.Artikel a WHERE a.Bestand > 1.5",
		"SELECT [a].[Nr] FROM [erp].[Artikel] AS [a]",
		"SELECT COUNT(*) AS n, dbo.fn(x) AS f FROM dbo.Meldungen WHERE Titel = 'a.b.c'",
	} {
		lx, err := lexSelectSQL("mssql", q)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if err := mcpDBCheckCrossDB("mssql", lx); err != nil {
			t.Errorf("%q abgelehnt: %v", q, err)
		}
	}
}

// Codex Runde 2 (0.82.94): MySQL – keine anderen Datenbanken in frei geschriebenen Abfragen.
func TestMCPDBMysqlCrossDB(t *testing.T) {
	for _, q := range []string{
		"SELECT nr FROM andere.meldungen",
		"SELECT nr FROM `andere`.`meldungen`",
		"SELECT m.nr FROM meldungen m JOIN andere.t x ON x.id = m.id",
		"SELECT m.nr FROM meldungen m, andere.t x WHERE x.id = m.id",
		"SELECT nr FROM meldungen WHERE nr IN (SELECT id FROM andere.t)",
		"SELECT (SELECT MAX(id) FROM andere.t) AS x FROM meldungen",
		"SELECT nr FROM (SELECT nr FROM andere.t) s",
		"SELECT a.b.c FROM t",
		"SELECT table_name FROM information_schema.tables",
		"SELECT user FROM mysql.user",
		"SELECT x FROM sys.version",
		"SELECT m.nr FROM meldungen m STRAIGHT_JOIN andere.t x ON x.id = m.id",
		"SELECT m.nr FROM meldungen m JOIN offen o ON o.nr = m.nr, andere.t x",
		"SELECT m.nr FROM meldungen m JOIN offen o USING (nr), andere.t x",
	} {
		lx, err := lexSelectSQL("mysql", q)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		err = mcpDBCheckCrossDB("mysql", lx)
		if err == nil {
			t.Errorf("%q angenommen", q)
		} else if !strings.Contains(err.Error(), "ohne Datenbanknamen") {
			t.Errorf("%q: Meldung %v", q, err)
		}
	}
	for _, q := range []string{
		"SELECT m.nr, m.titel FROM meldungen m WHERE m.werk = 'a.b'",
		"SELECT m.nr FROM meldungen AS m JOIN offen o ON o.nr = m.nr, weitere w WHERE w.nr = m.nr",
		"SELECT EXTRACT(YEAR FROM m.datum) AS j, TRIM(BOTH ' ' FROM m.titel) AS t FROM meldungen m",
		"SELECT COUNT(*) AS n FROM meldungen m WHERE m.nr IN (SELECT o.nr FROM offen o)",
	} {
		lx, err := lexSelectSQL("mysql", q)
		if err != nil {
			t.Fatalf("%q: %v", q, err)
		}
		if err := mcpDBCheckCrossDB("mysql", lx); err != nil {
			t.Errorf("%q abgelehnt: %v", q, err)
		}
	}
	// Namen anderer Datenbanken, die die Anmeldung sieht – auch wenn sie nur eine Spalte meinen.
	other := map[string]bool{"lager": true}
	lx, _ := lexSelectSQL("mysql", "SELECT lager.nr FROM meldungen lager")
	if err := mcpDBCheckMysqlOtherDBs(lx, other); err == nil {
		t.Error("Name einer anderen Datenbank angenommen")
	}
	lx, _ = lexSelectSQL("mysql", "SELECT m.nr FROM meldungen m")
	if err := mcpDBCheckMysqlOtherDBs(lx, other); err != nil {
		t.Error(err)
	}
}

// Codex Runde 1 (0.82.94): MySQL nur mit einer Anmeldung, die nur lesen darf.
func TestMCPMysqlGrantsWhy(t *testing.T) {
	ok := [][]string{
		{"GRANT USAGE ON *.* TO `leser`@`%`", "GRANT SELECT, SHOW VIEW ON `fremd`.* TO `leser`@`%`"},
		{"GRANT SELECT (`nr`, `titel`) ON `fremd`.`meldungen` TO `leser`@`%`"},
		{"GRANT USAGE ON *.* TO `leser`@`%` IDENTIFIED BY PASSWORD '*ABCDEF'"},
	}
	for _, g := range ok {
		if why := mcpMysqlGrantsWhy(g); why != "" {
			t.Errorf("%v: %s", g, why)
		}
	}
	bad := map[string][]string{
		"ALL PRIVILEGES": {"GRANT ALL PRIVILEGES ON *.* TO `root`@`%`"},
		"INSERT":         {"GRANT USAGE ON *.* TO `u`@`%`", "GRANT SELECT, INSERT, UPDATE ON `fremd`.* TO `u`@`%`"},
		"EXECUTE":        {"GRANT EXECUTE ON `fremd`.* TO `u`@`%`"},
		"FILE":           {"GRANT FILE ON *.* TO `u`@`%`"},
		"PROXY":          {"GRANT PROXY ON ''@'' TO `u`@`%`"},
		"GRANT OPTION":   {"GRANT SELECT ON `fremd`.* TO `u`@`%` WITH GRANT OPTION"},
		"Rollen":         {"GRANT `schreiber`@`%` TO `u`@`%`"},
		"BACKUP_ADMIN":   {"GRANT BACKUP_ADMIN,SYSTEM_VARIABLES_ADMIN ON *.* TO `u`@`%`"},
		"nicht prüfbar":  nil,
	}
	for want, g := range bad {
		why := mcpMysqlGrantsWhy(g)
		if why == "" || !strings.Contains(why, want) {
			t.Errorf("%v: %q ohne %q", g, why, want)
		}
		if strings.Contains(why, "ABCDEF") {
			t.Errorf("Meldung mit Rest der Zeile: %s", why)
		}
	}
	if why := mcpMysqlGrantsWhy([]string{"GRANT CREATE ON *.* TO `u`@`%` IDENTIFIED BY PASSWORD '*ABCDEF'"}); strings.Contains(why, "ABCDEF") || !strings.Contains(why, "CREATE") {
		t.Errorf("Kennwort-Hash in der Meldung: %s", why)
	}
}

// Codex Runde 1 (0.82.94): Sichten, die eine Kennwort-Spalte unter anderem Namen ausgeben.
func TestMCPDBViewHiddenSource(t *testing.T) {
	path := mcpDBTestSqlite(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE VIEW info AS SELECT nr, kennwort AS hinweis FROM meldungen`,
		`CREATE VIEW info2 AS SELECT nr, hinweis AS notiz FROM info`,
		`CREATE VIEW sauber AS SELECT o.nr, o.titel FROM offen o`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	h := &Handler{hasPermHook: mcpPermHook("import.read", permMCPReadExternal)}
	for _, c := range []struct{ tool, args string }{
		{"db_preview", `{"connection_id":"sqlite-1","table":"info"}`},
		{"db_preview", `{"connection_id":"sqlite-1","table":"info2"}`},
		{"db_distinct", `{"connection_id":"sqlite-1","table":"info2","column":"notiz"}`},
		{"db_query", `{"connection_id":"sqlite-1","sql":"SELECT nr, notiz FROM info2"}`},
		{"db_query", `{"connection_id":"sqlite-1","sql":"SELECT i.nr, i.hinweis AS x FROM [info] i"}`},
	} {
		out, err := mcpDBRun(t, h, c.tool, c.args)
		if err == nil || strings.Contains(out, "geheim") {
			t.Errorf("%s %s angenommen: %s", c.tool, c.args, out)
		} else if !strings.Contains(err.Error(), "Sicht") {
			t.Errorf("%s %s: Meldung %v", c.tool, c.args, err)
		}
	}
	for _, c := range []struct{ tool, args string }{
		{"db_preview", `{"connection_id":"sqlite-1","table":"offen"}`},
		{"db_preview", `{"connection_id":"sqlite-1","table":"sauber"}`},
		{"db_query", `{"connection_id":"sqlite-1","sql":"SELECT nr, titel FROM sauber"}`},
	} {
		if out, err := mcpDBRun(t, h, c.tool, c.args); err != nil || !strings.Contains(out, "Motor") {
			t.Errorf("%s %s: %v %s", c.tool, c.args, err, out)
		}
	}
}

// Codex Runde 1 (0.82.94): Schwärzen vor der JSON-Kodierung.
func TestMCPDBJSONRedactBeforeEncode(t *testing.T) {
	secret := "pw<&> x"
	c := &mcpDBConn{Cfg: map[string]string{"password": secret}}
	out, err := mcpDBJSON(c, map[string]any{
		"result": &mcpDBResult{Columns: []string{"a"}, Rows: [][]any{{"vorher " + secret + " nachher"}, {int64(12345678901234)}}},
		secret:   "Schlüssel",
	})
	if err != nil {
		t.Fatal(err)
	}
	enc, _ := json.Marshal(secret)
	for _, bad := range []string{secret, string(enc[1 : len(enc)-1]), "pw\u003c", "pw<"} {
		if strings.Contains(out, bad) {
			t.Errorf("Geheimnis in der Ausgabe (%q): %s", bad, out)
		}
	}
	if !strings.Contains(out, "vorher ") || !strings.Contains(out, "12345678901234") {
		t.Errorf("Ausgabe verändert: %s", out)
	}
}

// Codex Runde 2 (0.82.94): Sichten mit „*“ – umbenannt über eine eigene Spaltenliste oder
// über eine Tabelle mit geschützter Spalte – sind gesperrt.
func TestMCPDBViewStar(t *testing.T) {
	path := mcpDBTestSqlite(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE VIEW umben (a, b) AS SELECT * FROM offen`,
		`CREATE VIEW alles AS SELECT * FROM meldungen`,
		`CREATE VIEW alles2 AS SELECT m.* FROM meldungen m`,
		`CREATE VIEW ueber AS SELECT * FROM alles3`,
		`CREATE VIEW alles3 AS SELECT * FROM offen`,
		`CREATE VIEW eigen (a, b) AS SELECT nr, titel FROM meldungen`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	h := &Handler{hasPermHook: mcpPermHook("import.read", permMCPReadExternal)}
	for _, v := range []string{"umben", "alles", "alles2"} {
		out, err := mcpDBRun(t, h, "db_preview", `{"connection_id":"sqlite-1","table":"`+v+`"}`)
		if err == nil || strings.Contains(out, "geheim") || !strings.Contains(err.Error(), "„*“") {
			t.Errorf("%s: %v %s", v, err, out)
		}
		if _, err := mcpDBRun(t, h, "db_query", `{"connection_id":"sqlite-1","sql":"SELECT x.a FROM `+v+` x"}`); err == nil {
			t.Errorf("db_query über %s angenommen", v)
		}
	}
	for _, v := range []string{"alles3", "ueber", "eigen"} {
		if out, err := mcpDBRun(t, h, "db_preview", `{"connection_id":"sqlite-1","table":"`+v+`"}`); err != nil || !strings.Contains(out, "Motor") {
			t.Errorf("%s: %v %s", v, err, out)
		}
	}
	for def, want := range map[string]bool{
		"CREATE VIEW v (a, b) AS SELECT * FROM t":                   true,
		"CREATE OR ALTER VIEW [dbo].[v] ([a]) AS SELECT x FROM t":   true,
		"CREATE VIEW IF NOT EXISTS s.v(a) AS SELECT 1":              true,
		"CREATE VIEW dbo.v AS SELECT a FROM t":                      false,
		"CREATE VIEW v WITH SCHEMABINDING AS SELECT (a) FROM dbo.t": false,
	} {
		lx, err := sqlLex("mssql", def)
		if err != nil {
			t.Fatal(err)
		}
		if got := mcpDBViewColumnList(lx); got != want {
			t.Errorf("%q: Spaltenliste %v", def, got)
		}
	}
}

// Codex Runde 2 (0.82.94): Zugangsdaten werden vor dem Kürzen einer Zelle geschwärzt.
func TestMCPDBCellRedactBeforeCut(t *testing.T) {
	secret := "GeheimesKennwort-2026"
	c := &mcpDBConn{Cfg: map[string]string{"password": secret}}
	for _, cell := range []any{strings.Repeat("x", mcpDBMaxCell-5) + secret, []byte(strings.Repeat("y", mcpDBMaxCell-3) + secret + " Rest")} {
		got, _ := mcpDBCell(c, cell).(string)
		if strings.Contains(got, "Gehei") || !strings.Contains(got, redacted[:3]) {
			t.Errorf("Zelle: …%s", got[len(got)-40:])
		}
	}
	out, err := mcpDBJSON(c, map[string]any{"result": &mcpDBResult{Columns: []string{"a"}, Rows: [][]any{{mcpDBCell(c, strings.Repeat("z", mcpDBMaxCell-2)+secret)}}}})
	if err != nil || strings.Contains(out, "zGe") || strings.Contains(out, "Gehei") {
		t.Errorf("Ausgabe: %v %s", err, out)
	}
}

// Codex Runde 3 (0.82.94): geschützte Namen ohne Groß-/Kleinschreibung – im Namen selbst,
// in der Abfrage (auch in Anführung, mit Schema und Kurznamen), im Filter und in Sichten.
func TestMCPDBHiddenCaseInsensitive(t *testing.T) {
	for _, n := range []string{"UserPin", "USERPIN", "userpin", "UserPIN", "user_pin", "PinCode", "PINCODE", "pin2", "KundenPins"} {
		if !mcpDBHiddenName(n) {
			t.Errorf("%q nicht ausgeblendet", n)
		}
	}
	for _, n := range []string{"Spin", "SPINDEL", "Pinsel", "OPINION", "Shipping", "Spins"} {
		if mcpDBHiddenName(n) {
			t.Errorf("%q fälschlich ausgeblendet", n)
		}
	}
	path := mcpDBTestSqlite(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE TABLE benutzer (id INTEGER PRIMARY KEY, name TEXT, UserPin TEXT, UserPinHash TEXT)`,
		`INSERT INTO benutzer VALUES (1, 'Anna', 'geheim-pin', 'geheim-hash')`,
		`CREATE VIEW notizen AS SELECT id, userpinhash AS notiz FROM benutzer`,
		`CREATE VIEW namen AS SELECT b.id, b.name FROM benutzer b`,
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	h := &Handler{hasPermHook: mcpPermHook("import.read", permMCPReadExternal)}
	for _, q := range []string{
		"SELECT b.[UserPIN] AS info FROM benutzer b",
		"SELECT USERPIN AS x FROM benutzer",
		"SELECT userpin AS x FROM benutzer",
		`SELECT "USERPINHASH" AS x FROM main.benutzer`,
		"SELECT b.userpinhash AS x FROM main.benutzer AS b",
		"SELECT name FROM benutzer WHERE userpinhash LIKE 'g%'",
		"SELECT x.y FROM (SELECT userpinhash AS y FROM benutzer) x",
		"WITH a AS (SELECT USERPINHASH AS y FROM benutzer) SELECT y FROM a",
		"SELECT notiz FROM notizen",
		"SELECT name FROM pragma_table_info('benutzer')",
		"SELECT nr FROM gibtsnicht",
	} {
		b, _ := json.Marshal(map[string]string{"connection_id": "sqlite-1", "sql": q})
		if out, err := mcpDBRun(t, h, "db_query", string(b)); err == nil || strings.Contains(out, "geheim") {
			t.Errorf("db_query %q angenommen: %s", q, out)
		}
	}
	for _, c := range []struct{ tool, args string }{
		{"db_preview", `{"connection_id":"sqlite-1","table":"benutzer","filter":"userpinhash LIKE 'g%'"}`},
		{"db_preview", `{"connection_id":"sqlite-1","table":"benutzer","filter":"[USERPINHASH] IS NOT NULL"}`},
		{"db_distinct", `{"connection_id":"sqlite-1","table":"benutzer","column":"USERPINHASH"}`},
		{"db_preview", `{"connection_id":"sqlite-1","table":"notizen"}`},
	} {
		if out, err := mcpDBRun(t, h, c.tool, c.args); err == nil || strings.Contains(out, "geheim") {
			t.Errorf("%s %s angenommen: %s", c.tool, c.args, out)
		}
	}
	for _, q := range []string{"SELECT id, name FROM benutzer", "SELECT n.name FROM namen n",
		"WITH a AS (SELECT nr, titel FROM meldungen) SELECT a.nr FROM a", "SELECT nr FROM meldungen WHERE nr IN (SELECT id FROM benutzer)"} {
		b, _ := json.Marshal(map[string]string{"connection_id": "sqlite-1", "sql": q})
		if out, err := mcpDBRun(t, h, "db_query", string(b)); err != nil || strings.Contains(out, "geheim") {
			t.Errorf("db_query %q: %v %s", q, err, out)
		}
	}
	out, err := mcpDBRun(t, h, "db_preview", `{"connection_id":"sqlite-1","table":"benutzer"}`)
	if err != nil || strings.Contains(out, "geheim") || !strings.Contains(out, "Anna") {
		t.Errorf("db_preview benutzer: %v %s", err, out)
	}
}

// Codex Runde 3 (0.82.94): gelesene Objekte einer Abfrage oder Sicht.
func TestMCPDBRefObjects(t *testing.T) {
	for _, c := range []struct{ kind, q, want string }{
		{"mysql", "select `db`.`t`.`a` AS `a` from (`db`.`t` join `db`.`u` on((`t`.`a` = `u`.`a`)))", "db.t|db.u"},
		{"mssql", "SELECT a.Nr FROM erp.Artikel a WITH (NOLOCK) CROSS APPLY dbo.fn(a.Nr) f, [dbo].[X] x WHERE a.Nr IN (SELECT Nr FROM dbo.Y)", "erp.Artikel|dbo.fn()|dbo.X|dbo.Y"},
		{"sqlite", "WITH a AS (SELECT nr FROM meldungen), b (x) AS (SELECT 1) SELECT EXTRACT(YEAR FROM d) FROM a JOIN b ON 1=1 WHERE a.x IS NOT DISTINCT FROM b.x", "meldungen"},
		{"sqlite", "SELECT COALESCE(SELECT max(nr) FROM innen, 0) AS m FROM aussen", "innen|aussen"},
	} {
		lx, err := sqlLex(c.kind, c.q)
		if err != nil {
			t.Fatal(err)
		}
		refs, ok := mcpDBRefObjects(c.q, lx)
		var got []string
		for _, r := range refs {
			s := r.String()
			if r.Fn {
				s += "()"
			}
			got = append(got, s)
		}
		if !ok || strings.Join(got, "|") != c.want {
			t.Errorf("%q: %v %v", c.q, ok, got)
		}
	}
	// Nicht eindeutig zuordenbar: MySQL-Text in "…" bzw. ein Name „_q_“.
	for _, c := range []struct{ kind, q string }{{"mysql", `SELECT a FROM t WHERE b = "x"`}, {"sqlite", `SELECT _q_ FROM [t]`}} {
		lx, err := sqlLex(c.kind, c.q)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := mcpDBRefObjects(c.q, lx); ok {
			t.Errorf("%q als prüfbar angenommen", c.q)
		}
	}
}

// Codex Runde 3 (0.82.94): Eine Sicht, die ein Objekt liest, das im Katalog dieser Anmeldung
// fehlt (MySQL SQL SECURITY DEFINER) oder dessen Spalten nicht lesbar sind, ist gesperrt.
func TestMCPDBViewUnknownObject(t *testing.T) {
	path := mcpDBTestSqlite(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`CREATE VIEW innen AS SELECT nr, titel AS h FROM meldungen`,
		`CREATE VIEW aussen AS SELECT nr, h AS notiz FROM innen`,
		`CREATE TABLE weg (a TEXT)`,
		`CREATE VIEW ueberweg AS SELECT a FROM weg`,
		"DROP " + "TABLE weg",
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	c, err := mcpDBConnHook(nil, nil, "sqlite-1")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	tables, err := mcpDBTables(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	aussen, err := mcpDBFindTable(tables, "aussen")
	if err != nil {
		t.Fatal(err)
	}
	if err := mcpDBViewCheck(ctx, c, tables, aussen); err != nil {
		t.Errorf("vollständiger Katalog: %v", err)
	}
	// Katalog ohne „innen“ – so sieht ihn eine Anmeldung ohne Rechte an der inneren Sicht.
	var stub []mcpDBTable
	for _, tb := range tables {
		if tb.Name != "innen" {
			stub = append(stub, tb)
		}
	}
	if err := mcpDBViewCheck(ctx, c, stub, aussen); err == nil || !strings.Contains(err.Error(), "nicht auffindbar") {
		t.Errorf("Sicht über unsichtbare Sicht: %v", err)
	}
	h := &Handler{hasPermHook: mcpPermHook("import.read", permMCPReadExternal)}
	if out, err := mcpDBRun(t, h, "db_preview", `{"connection_id":"sqlite-1","table":"ueberweg"}`); err == nil {
		t.Errorf("Sicht über gelöschte Tabelle angenommen: %s", out)
	}
}

// Codex Runde 3 (0.82.94): Binärwerte nie als Hex, nur als Art und Länge.
func TestMCPDBCellBinary(t *testing.T) {
	secret := "GeheimesKennwort-2026"
	c := &mcpDBConn{Cfg: map[string]string{"password": secret}}
	bin := append([]byte{0xff, 0xfe}, []byte(secret)...)
	for _, v := range []any{bin, string(bin)} {
		got, _ := mcpDBCell(c, v).(string)
		if got != "(Binärwert, 23 Byte)" {
			t.Errorf("Binärwert: %q", got)
		}
	}
	big := make([]byte, 4000)
	big[0] = 0xff
	if got := mcpDBCell(c, big); got != "(Binärwert, 4000 Byte)" {
		t.Errorf("großer Binärwert: %v", got)
	}
}

// Codex Runde 4 (0.82.94): Ein qualifizierter Name passt nur zum Katalogeintrag, wenn auch
// Schema bzw. Datenbank stimmen – sonst gilt das Objekt als unsichtbar (gesperrt).
func TestMCPDBResolveRefQualified(t *testing.T) {
	ref := func(p ...string) mcpDBObjRef { return mcpDBObjRef{Parts: p} }
	my := []mcpDBTable{{Name: "kunden", Type: "Tabelle"}}
	for _, c := range []struct {
		kind, cur string
		tables    []mcpDBTable
		r         mcpDBObjRef
		want      int
	}{
		{"mysql", "erp", my, ref("kunden"), 1},
		{"mysql", "erp", my, ref("erp", "kunden"), 1},
		{"mysql", "erp", my, ref("fremd", "kunden"), 0},
		{"mysql", "erp", my, ref("ERP", "kunden"), 0},
		{"mysql", "", my, ref("erp", "kunden"), 0},
		{"mysql", "erp", my, ref("x", "erp", "kunden"), 0},
		{"sqlite", "", my, ref("main", "kunden"), 1},
		{"sqlite", "", my, ref("temp", "kunden"), 0},
		{"sqlite", "", my, ref("aux", "kunden"), 0},
		{"mssql", "", []mcpDBTable{{Schema: "dbo", Name: "X"}, {Schema: "erp", Name: "X"}}, ref("X"), 2},
		{"mssql", "", []mcpDBTable{{Schema: "dbo", Name: "X"}, {Schema: "erp", Name: "X"}}, ref("dbo", "X"), 1},
		{"mssql", "", []mcpDBTable{{Schema: "dbo", Name: "X"}}, ref("sec", "X"), 0},
		{"mssql", "", []mcpDBTable{{Schema: "dbo", Name: "X"}}, ref("Fremd", "dbo", "X"), 0},
		{"mssql", "", []mcpDBTable{{Schema: "dbo", Name: "X"}}, ref("Fremd", "", "X"), 0},
	} {
		if got := mcpDBResolveRef(c.kind, c.cur, c.tables, c.r); len(got) != c.want {
			t.Errorf("%s %q %v: %d Treffer, erwartet %d", c.kind, c.cur, c.r.Parts, len(got), c.want)
		}
	}
	// Ende zu Ende (SQLite): temp.… bzw. eine angehängte Datenbank stehen nicht im Katalog.
	mcpDBTestSqlite(t)
	h := &Handler{hasPermHook: mcpPermHook("import.read", permMCPReadExternal)}
	for _, q := range []string{"SELECT nr FROM temp.meldungen", "SELECT nr FROM aux.meldungen"} {
		b, _ := json.Marshal(map[string]string{"connection_id": "sqlite-1", "sql": q})
		if out, err := mcpDBRun(t, h, "db_query", string(b)); err == nil || !strings.Contains(err.Error(), "nicht auffindbar") {
			t.Errorf("db_query %q nicht als unsichtbar gesperrt: %v %s", q, err, out)
		}
	}
	b, _ := json.Marshal(map[string]string{"connection_id": "sqlite-1", "sql": "SELECT nr FROM main.meldungen"})
	if out, err := mcpDBRun(t, h, "db_query", string(b)); err != nil {
		t.Errorf("main.meldungen: %v %s", err, out)
	}
}

// Codex Runde 4 (0.82.94): Geschützte Namen auch ohne Akzente und Zeichenbreite – SQL Server
// löst Namen je nach Kollation so auf.
func TestMCPDBHiddenAccentWidth(t *testing.T) {
	for _, n := range []string{"Kénnwort", "Ｐａｓｓｗｏｒｄ", "PASSWÖRD", "Tökén", "ＵｓｅｒＰｉｎ", "Paßwd", "Secrét", "pín"} {
		if !mcpDBHiddenName(n) {
			t.Errorf("%q nicht ausgeblendet", n)
		}
	}
	for _, n := range []string{"Spíndel", "Pínsel", "Straße", "Bemerkung"} {
		if mcpDBHiddenName(n) {
			t.Errorf("%q fälschlich ausgeblendet", n)
		}
	}
	if got := mcpDBFold("ＡÉß"); got != "aess" {
		t.Errorf("mcpDBFold: %q", got)
	}
	hidden := map[string]bool{"userpinhash": true}
	for _, q := range []string{"SELECT UserPínHash AS x FROM t", "SELECT ＵＳＥＲＰＩＮＨＡＳＨ AS x FROM t", "SELECT [UsérPinHásh] AS x FROM t"} {
		lx, err := sqlLex("mssql", q)
		if err != nil {
			t.Fatal(err)
		}
		if mcpDBHiddenNameIn(lx, hidden) == "" {
			t.Errorf("%q nicht erkannt", q)
		}
	}
	lx, _ := sqlLex("mssql", "SELECT Nr AS x FROM t")
	if n := mcpDBHiddenNameIn(lx, hidden); n != "" {
		t.Errorf("Nr fälschlich erkannt: %q", n)
	}
	// Ergebnisspalten: ein Alias, der eine geschützte Spalte des Katalogs nur mit Akzent
	// trifft, wird ausgeblendet.
	if !mcpDBFoldSet(hidden)[mcpDBFold("UsérPinHash")] {
		t.Error("Ergebnisspalte mit Akzent nicht ausgeblendet")
	}
}
