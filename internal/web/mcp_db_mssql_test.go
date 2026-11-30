package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

// KI-Zugang (MCP, 0.82.94) gegen den Labor-SQL-Server (PDH_TEST_MSSQL_DSN, Anmeldung pdh_sync):
// Katalog, gebaute Abfragen, und db_query nur mit einer Anmeldung, die nur lesen darf.
// Mit PDH_TEST_MSSQL_SA_DSN (sa im Labor) legt der Test zusätzlich die Anmeldung
// pdh_mcp_lesen (nur db_datareader) an und prüft db_query damit.

func mcpDBLabHook(t *testing.T, cfg map[string]string) {
	t.Helper()
	old := mcpDBConnHook
	mcpDBConnHook = func(_ *Handler, _ *http.Request, id string) (*mcpDBConn, error) {
		d, _, err := openSQLConnection("mssql", cfg)
		if err != nil {
			return nil, err
		}
		return &mcpDBConn{ID: id, Name: "Labor", Kind: "mssql", Direction: "import", Cfg: cfg, DB: d}, nil
	}
	t.Cleanup(func() { mcpDBConnHook = old })
}

func TestMCPDBMssqlLab(t *testing.T) {
	cfg := labMssqlConfig(t)
	cfg["use_tls"] = "false"
	mcpDBLabHook(t, cfg)
	h := &Handler{hasPermHook: mcpPermHook("import.read", permMCPReadExternal)}

	out, err := mcpDBRun(t, h, "db_tables", `{"connection_id":"lab"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"table":"dbo.Meldungen"`, `"table":"erp.Artikel"`, `{"table":"dbo.MeldungenOffen","type":"Sicht"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("db_tables ohne %s: %s", want, out)
		}
	}

	out, err = mcpDBRun(t, h, "db_describe", `{"connection_id":"lab","table":"Meldungen"}`)
	if err != nil {
		t.Fatal(err)
	}
	var d mcpDBDesc
	_ = json.Unmarshal([]byte(out), &d)
	nr, _ := d.column("MeldungNr")
	rv, _ := d.column("RV")
	if d.Table != "dbo.Meldungen" || !nr.Key || !nr.Identity || !rv.RowVersion || len(d.Triggers) != 1 {
		t.Errorf("db_describe dbo.Meldungen: %s", out)
	}
	out, err = mcpDBRun(t, h, "db_describe", `{"connection_id":"lab","table":"dbo.MeldungenOffen"}`)
	if err != nil || !strings.Contains(out, `"type":"Sicht"`) || !strings.Contains(out, `"name":"Werk"`) {
		t.Errorf("db_describe Sicht: %v %s", err, out)
	}
	out, err = mcpDBRun(t, h, "db_describe", `{"connection_id":"lab","table":"dbo.MeldungenGuid"}`)
	if err != nil || !strings.Contains(out, `"unique_keys":[["Id","Werk"]]`) {
		t.Errorf("db_describe Guid: %v %s", err, out)
	}

	out, err = mcpDBRun(t, h, "db_preview", `{"connection_id":"lab","table":"erp.Artikel","filter":"Bestand > 5","limit":1}`)
	if err != nil || !strings.Contains(out, `[1,"Lager 6204",12]`) || !strings.Contains(out, `"truncated":true`) {
		t.Errorf("db_preview: %v %s", err, out)
	}
	out, err = mcpDBRun(t, h, "db_preview", `{"connection_id":"lab","table":"dbo.MeldungenGuid","columns":["Id"],"limit":1}`)
	if err != nil || !strings.Contains(out, "-") || strings.Contains(out, "0x") {
		t.Errorf("GUID als Text: %v %s", err, out)
	}
	out, err = mcpDBRun(t, h, "db_distinct", `{"connection_id":"lab","table":"dbo.MeldungenGuid","column":"Werk"}`)
	if err != nil || !strings.Contains(out, `"columns":["wert","anzahl"]`) {
		t.Errorf("db_distinct: %v %s", err, out)
	}
	if _, err := mcpDBRun(t, h, "db_preview", `{"connection_id":"lab","table":"erp.Artikel","filter":"Nr = 1 WAITFOR DELAY '0:0:5'"}`); err == nil {
		t.Error("WAITFOR im Filter angenommen")
	}

	// pdh_sync darf ändern (Abgleich) → keine frei geschriebenen Abfragen.
	_, err = mcpDBRun(t, h, "db_query", `{"connection_id":"lab","sql":"SELECT TOP 1 Nr FROM erp.Artikel"}`)
	if err == nil || !strings.Contains(err.Error(), "gesperrt") {
		t.Errorf("db_query mit Schreib-Anmeldung: %v", err)
	}
	if why := mcpMssqlReadOnly(context.Background(), mcpDBLabOpen(t, cfg)); why == "" {
		t.Error("pdh_sync gilt als nur lesend")
	} else {
		t.Logf("pdh_sync: %s", why)
	}

	sa := os.Getenv("PDH_TEST_MSSQL_SA_DSN")
	if sa == "" {
		t.Log("PDH_TEST_MSSQL_SA_DSN nicht gesetzt – db_query mit Nur-lesen-Anmeldung nicht geprüft")
		return
	}
	adm, err := sql.Open("sqlserver", sa)
	if err != nil {
		t.Fatal(err)
	}
	defer adm.Close()
	const pw = "Lab-Lesen-Kennwort-2026!"
	for _, s := range []string{
		`IF SUSER_ID('pdh_mcp_lesen') IS NULL CREATE LOGIN pdh_mcp_lesen WITH PASSWORD = '` + pw + `', CHECK_POLICY = OFF`,
		`USE Fremd; IF USER_ID('pdh_mcp_lesen') IS NULL CREATE USER pdh_mcp_lesen FOR LOGIN pdh_mcp_lesen; ALTER ROLE db_datareader ADD MEMBER pdh_mcp_lesen`,
	} {
		if _, err := adm.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	ro := map[string]string{}
	for k, v := range cfg {
		ro[k] = v
	}
	ro["username"], ro["password"] = "pdh_mcp_lesen", pw
	if why := mcpMssqlReadOnly(context.Background(), mcpDBLabOpen(t, ro)); why != "" {
		t.Fatalf("db_datareader gilt nicht als nur lesend: %s", why)
	}
	mcpDBLabHook(t, ro)
	out, err = mcpDBRun(t, h, "db_query", `{"connection_id":"lab-ro","sql":"SELECT TOP 2 Nr, Bezeichnung FROM erp.Artikel ORDER BY Nr"}`)
	if err != nil || !strings.Contains(out, `[1,"Lager 6204"]`) {
		t.Errorf("db_query: %v %s", err, out)
	}
	for _, q := range []string{"SELECT 1 AS x COMMIT", "SELECT [a'] DELETE FROM erp.Artikel SELECT 1 AS ['b]", "SELECT 1 WAITFOR DELAY '0:0:5'",
		"SELECT (SELECT * FROM erp.Artikel FOR JSON PATH) AS j", "SELECT Nr FROM erp.Artikel FOR XML PATH", "SELECT TOP 1 * FROM erp.Artikel"} {
		b, _ := json.Marshal(map[string]string{"connection_id": "lab-ro", "sql": q})
		if out, err := mcpDBRun(t, h, "db_query", string(b)); err == nil {
			t.Errorf("%q angenommen: %s", q, out)
		}
	}
	// Andere Datenbanken desselben Servers: abgelehnt (Codex Runde 1).
	for _, q := range []string{"SELECT Nr FROM Fremd.erp.Artikel", "SELECT name FROM master.sys.databases",
		"SELECT Nr FROM [Fremd].[erp].[Artikel]", "SELECT name FROM master..sysdatabases"} {
		b, _ := json.Marshal(map[string]string{"connection_id": "lab-ro", "sql": q})
		if out, err := mcpDBRun(t, h, "db_query", string(b)); err == nil || !strings.Contains(err.Error(), "drei oder mehr Teilen") {
			t.Errorf("%q: %v %s", q, err, out)
		}
	}
	// Sichten: ohne VIEW DEFINITION nicht prüfbar → gesperrt; mit dem Recht lesbar; eine
	// Sicht, die ein Kennwort unter anderem Namen ausgibt, bleibt gesperrt.
	for _, s := range []string{
		`USE Fremd; IF OBJECT_ID('dbo.ZzMcpBenutzer') IS NULL CREATE TABLE dbo.ZzMcpBenutzer (Id int PRIMARY KEY, Name nvarchar(50), Kennwort nvarchar(50))`,
		`USE Fremd; IF NOT EXISTS (SELECT 1 FROM dbo.ZzMcpBenutzer) INSERT INTO dbo.ZzMcpBenutzer VALUES (1, N'Anna', N'Geheim-Anna')`,
		`USE Fremd; EXEC('CREATE OR ALTER VIEW dbo.ZzMcpInfo AS SELECT Id, Kennwort AS Hinweis FROM dbo.ZzMcpBenutzer')`,
		`USE Fremd; EXEC('CREATE OR ALTER VIEW dbo.ZzMcpInfo2 AS SELECT i.Id, i.Hinweis AS Notiz FROM dbo.ZzMcpInfo i')`,
		// Codex Runde 2: „*“ mit eigener Spaltenliste benennt das Kennwort um; „b.*“ über eine
		// Tabelle mit Kennwort-Spalte.
		`USE Fremd; EXEC('CREATE OR ALTER VIEW dbo.ZzMcpInfo3 (Id, Name, Notiz) AS SELECT * FROM dbo.ZzMcpBenutzer')`,
		`USE Fremd; EXEC('CREATE OR ALTER VIEW dbo.ZzMcpInfo4 AS SELECT b.* FROM dbo.ZzMcpBenutzer b')`,
	} {
		if _, err := adm.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	defer adm.Exec(`USE Fremd; DROP VIEW IF EXISTS dbo.ZzMcpInfo4; DROP VIEW IF EXISTS dbo.ZzMcpInfo3; DROP VIEW IF EXISTS dbo.ZzMcpInfo2; DROP VIEW IF EXISTS dbo.ZzMcpInfo; DROP TABLE IF EXISTS dbo.ZzMcpBenutzer; REVOKE VIEW DEFINITION TO pdh_mcp_lesen`)
	if _, err := mcpDBRun(t, h, "db_preview", `{"connection_id":"lab-ro","table":"dbo.MeldungenOffen"}`); err == nil || !strings.Contains(err.Error(), "VIEW DEFINITION") {
		t.Errorf("Sicht ohne VIEW DEFINITION: %v", err)
	}
	if _, err := adm.Exec(`USE Fremd; GRANT VIEW DEFINITION TO pdh_mcp_lesen`); err != nil {
		t.Fatal(err)
	}
	if why := mcpMssqlReadOnly(context.Background(), mcpDBLabOpen(t, ro)); why != "" {
		t.Errorf("VIEW DEFINITION gilt nicht als nur lesend: %s", why)
	}
	if out, err := mcpDBRun(t, h, "db_preview", `{"connection_id":"lab-ro","table":"dbo.MeldungenOffen","limit":1}`); err != nil {
		t.Errorf("Sicht mit VIEW DEFINITION: %v %s", err, out)
	}
	for _, c := range []struct{ tool, args string }{
		{"db_preview", `{"connection_id":"lab-ro","table":"dbo.ZzMcpInfo"}`},
		{"db_preview", `{"connection_id":"lab-ro","table":"dbo.ZzMcpInfo2"}`},
		{"db_distinct", `{"connection_id":"lab-ro","table":"dbo.ZzMcpInfo2","column":"Notiz"}`},
		{"db_query", `{"connection_id":"lab-ro","sql":"SELECT Id, Notiz FROM dbo.ZzMcpInfo2"}`},
	} {
		if out, err := mcpDBRun(t, h, c.tool, c.args); err == nil || strings.Contains(out, "Geheim-Anna") || !strings.Contains(err.Error(), "Kennwort") {
			t.Errorf("%s %s: %v %s", c.tool, c.args, err, out)
		}
	}
	for _, c := range []struct{ tool, args string }{
		{"db_preview", `{"connection_id":"lab-ro","table":"dbo.ZzMcpInfo3"}`},
		{"db_distinct", `{"connection_id":"lab-ro","table":"dbo.ZzMcpInfo3","column":"Notiz"}`},
		{"db_query", `{"connection_id":"lab-ro","sql":"SELECT Id, Notiz FROM dbo.ZzMcpInfo3"}`},
		{"db_preview", `{"connection_id":"lab-ro","table":"dbo.ZzMcpInfo4"}`},
		{"db_query", `{"connection_id":"lab-ro","sql":"SELECT Id, Name FROM dbo.ZzMcpInfo4"}`},
	} {
		if out, err := mcpDBRun(t, h, c.tool, c.args); err == nil || strings.Contains(out, "Geheim-Anna") || !strings.Contains(err.Error(), "Sicht") {
			t.Errorf("Sicht mit *: %s %s: %v %s", c.tool, c.args, err, out)
		}
	}
	// Die Sichtprüfung mit sys.dm_sql_referenced_entities findet die gelesene Kennwort-Spalte.
	if cols, err := mcpDBMssqlReferencedColumns(context.Background(), &mcpDBConn{Kind: "mssql", DB: mcpDBLabOpen(t, ro)}, mcpDBTable{Schema: "dbo", Name: "ZzMcpInfo3", Type: "Sicht"}); err != nil || !strings.Contains(strings.Join(cols, ","), "Kennwort") {
		t.Errorf("gelesene Spalten: %v %v", err, cols)
	}
	// Prüfung der Anmeldung ohne Zwischenspeicher (Codex Runde 2): direkt vor der
	// Rechteänderung geht db_query, direkt danach nicht mehr.
	if _, err := mcpDBRun(t, h, "db_query", `{"connection_id":"lab-ro","sql":"SELECT TOP 1 Nr FROM erp.Artikel"}`); err != nil {
		t.Errorf("db_query vor der Rechteänderung: %v", err)
	}

	// Mitglied von db_datawriter → wieder gesperrt.
	if _, err := adm.Exec(`USE Fremd; ALTER ROLE db_datawriter ADD MEMBER pdh_mcp_lesen`); err != nil {
		t.Fatal(err)
	}
	defer adm.Exec(`USE Fremd; ALTER ROLE db_datawriter DROP MEMBER pdh_mcp_lesen`)
	if why := mcpMssqlReadOnly(context.Background(), mcpDBLabOpen(t, ro)); !strings.Contains(why, "db_datawriter") {
		t.Errorf("db_datawriter nicht erkannt: %q", why)
	}
	if _, err := mcpDBRun(t, h, "db_query", `{"connection_id":"lab-ro","sql":"SELECT TOP 1 Nr FROM erp.Artikel"}`); err == nil || !strings.Contains(err.Error(), "db_datawriter") {
		t.Errorf("db_query direkt nach der Rechteänderung: %v", err)
	}
}

func mcpDBLabOpen(t *testing.T, cfg map[string]string) *sql.DB {
	t.Helper()
	d, _, err := openSQLConnection("mssql", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
