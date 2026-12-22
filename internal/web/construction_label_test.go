package web

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

func TestConstructionLabelOf(t *testing.T) {
	if got := constructionLabelOf("Halle 3 › Linie 4 (neu)"); got != "Halle 3 › Linie 4 (neu) – Im Bau" {
		t.Errorf("constructionLabelOf: %q", got)
	}
	if got := constructionLabelOf(""); got != "Im Bau" {
		t.Errorf("ohne Pfad: %q", got)
	}
}

// TestConstructionLabelFor: die reine Regel hinter constructionInfraLabel.
func TestConstructionLabelFor(t *testing.T) {
	const (
		halle  = "00000000-0000-0000-0000-00000000000a"
		linie  = "00000000-0000-0000-0000-00000000000b"
		presse = "00000000-0000-0000-0000-00000000000c"
	)
	full := "Halle 3 › Linie 4 (neu) › Presse"
	asked := 0
	rootPath := func(root string) (string, error) {
		asked++
		if root != linie {
			t.Errorf("Pfad für %s statt für den obersten Knoten", root)
		}
		return "Halle 3 › Linie 4 (neu)", nil
	}
	locked := constructionSight{Blocked: map[string]bool{linie: true, presse: true}, Root: map[string]string{linie: linie, presse: linie}}
	member := constructionSight{Member: map[string]bool{linie: true, presse: true}, Root: map[string]string{linie: linie, presse: linie}}

	if got, l := constructionLabelFor(locked, strings.ToUpper(presse), full, rootPath); !l || got != "Halle 3 › Linie 4 (neu) – Im Bau" {
		t.Errorf("gesperrt: %q %v", got, l)
	}
	if got, l := constructionLabelFor(locked, linie, "Halle 3 › Linie 4 (neu)", rootPath); !l || got != "Halle 3 › Linie 4 (neu) – Im Bau" {
		t.Errorf("oberster Knoten gesperrt: %q %v", got, l)
	}
	if got, l := constructionLabelFor(locked, halle, "Halle 3", rootPath); l || got != "Halle 3" {
		t.Errorf("Halle: %q %v", got, l)
	}
	if got, l := constructionLabelFor(member, presse, full, rootPath); l || got != full {
		t.Errorf("Mitglied: %q %v", got, l)
	}
	if got, l := constructionLabelFor(locked, "", "", rootPath); l || got != "" {
		t.Errorf("ohne Anlage: %q %v", got, l)
	}
	if got, l := constructionLabelFor(constructionSight{Broken: true}, halle, "Halle 3", rootPath); !l || got != "Im Bau" {
		t.Errorf("Stand nicht ladbar: %q %v", got, l)
	}
	failing := func(string) (string, error) { return "", errors.New("weg") }
	if got, l := constructionLabelFor(locked, presse, full, failing); !l || got != "Im Bau" {
		t.Errorf("Pfad nicht ladbar: %q %v", got, l)
	}
	if asked != 2 {
		t.Errorf("Pfad %d-mal gefragt, erwartet 2", asked)
	}

	if got := constructionInfraLink(locked, presse, "/a/"+presse); got != "/infrastructure/"+linie {
		t.Errorf("Verweis gesperrt: %q", got)
	}
	if got := constructionInfraLink(member, presse, "/a/"+presse); got != "/a/"+presse {
		t.Errorf("Verweis Mitglied: %q", got)
	}
	if got := constructionInfraLink(constructionSight{Broken: true}, presse, "/a/"+presse); got != "" {
		t.Errorf("Verweis ohne Stand: %q", got)
	}
}

// constructionLabelSites: Funktionen, die an IT-Geräten oder Messstellen eine Anlage ausgeben
// (InfraName, InfraPath, InfrastructureName, „infra_label“) – leer: muss constructionInfraLabel
// bzw. constructionLabeler aufrufen; sonst der Grund, warum nicht.
var constructionLabelSites = map[string]map[string]string{
	"handler.go": {
		"ITPage":            "",
		"ITDetail":          "",
		"ITCreate":          "Antwort nach dem Anlegen: an eine Anlage im Bau legt nur ein Mitglied an (Schreibnetz, Festlegung 15)",
		"itAssetDetailView": "roh; ITDetail, loadAssetInfo und assetLabelItems setzen die Anzeige",
	},
	"asset_info.go": {
		"AssetInfoPage":   "",
		"loadAssetInfo":   "roh; AssetInfoPage setzt die Anzeige (app_scan.go: App, B2)",
		"assetLabelItems": "",
	},
	"energy_meters.go": {
		"EnergyMetersPage":  "",
		"newMeterRow":       "roh; EnergyMetersPage setzt InfraPath vorher über den Labeler",
		"meterQueryMatches": "liest die schon ersetzte Anzeige (EnergyMetersPage), gibt nichts aus",
	},
	"zeit_ziele.go": {
		"TimeITAssets": "",
	},
}

// constructionLabelSQLExempt: Funktionen, deren SQL IT-Geräte bzw. Messstellen und die Tabelle
// infrastructure zusammen liest, ohne die Anlage eines IT-Geräts oder einer Messstelle auszugeben
// („Datei Funktion“ → Grund).
var constructionLabelSQLExempt = map[string]string{
	"assignment_new.go AssignmentNewPage": "liest vom IT-Gerät nur den Namen; die Anlagen-Joins gehören zu Vorgängen (sightSQL, Aufgabe 3)",
	"design_slide_data.go DesignSlidePick": "Auswahl für Folienobjekte: Messstellen und Anlagen im Bau, die die Person nicht sehen darf, werden vor der Ausgabe verworfen (maySeeInfraRec / withoutBlocked)",
	"perm_gate.go recordDeptQuery":       "nur Abteilungen über die Anlage für die Rechteprüfung (Abfragen aus recordDeptQuery), keine Ausgabe einer Anlage",
	"perm_gate.go recordDepartmentsBatch": "nur Abteilungen über die Anlage für die Rechteprüfung (Abfragen aus recordDeptQuery), keine Ausgabe einer Anlage",
	"view_rights.go viewDepartments":      "nur Abteilungen über die Anlage für die Rechteprüfung (Abfragen aus recordDeptQuery), keine Ausgabe einer Anlage",
	"view_rights.go allRecordDepartments": "nur Abteilungen über die Anlage für die Rechteprüfung (Abfragen aus recordDeptQuery), keine Ausgabe einer Anlage",
}

// constructionLabelOutside: Ausgaben außerhalb der geprüften Dateien (Grund).
var constructionLabelOutside = map[string]string{
	"/api/v1/it (internal/modules/it, InfraName)": "Schnittstelle: B2",
}

// TestConstructionLabelSites (Wächter): Jede Funktion in handler.go, asset_info.go und
// energy_meters.go, die eine Anlage eines IT-Geräts oder einer Messstelle ausgibt, steht in
// constructionLabelSites und ruft – ohne Grund – den Labeler auf.
func TestConstructionLabelSites(t *testing.T) {
	for k, why := range constructionLabelOutside {
		if strings.TrimSpace(why) == "" {
			t.Errorf("%s: ohne Grund", k)
		}
	}
	for file, sites := range constructionLabelSites {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, filepath.Clean(file), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			uses, calls := false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					switch x.Sel.Name {
					case "InfraPath", "InfrastructureName", "InfraName":
						uses = true
					case "constructionInfraLabel", "constructionLabeler":
						calls = true
					}
				case *ast.BasicLit:
					if x.Value == `"infra_label"` {
						uses = true
					}
				}
				return true
			})
			why, listed := sites[name]
			if listed {
				found[name] = true
			}
			isITOrMeter := strings.HasPrefix(name, "IT") || strings.HasPrefix(name, "it") || strings.Contains(name, "Meter") ||
				strings.Contains(name, "Asset") || strings.Contains(name, "asset") || strings.Contains(name, "meter")
			switch {
			case listed && why == "" && !calls:
				t.Errorf("%s: %s gibt eine Anlage aus, ruft aber constructionInfraLabel/constructionLabeler nicht auf", file, name)
			case listed && why != "" && !uses:
				t.Errorf("%s: %s steht mit Grund in constructionLabelSites, gibt aber keine Anlage aus – Eintrag entfernen", file, name)
			case !listed && uses && isITOrMeter:
				t.Errorf("%s: %s gibt eine Anlage eines IT-Geräts bzw. einer Messstelle aus – über constructionInfraLabel oder mit Grund in constructionLabelSites", file, name)
			}
		}
		for name := range sites {
			if !found[name] {
				t.Errorf("%s: %s aus constructionLabelSites gibt es nicht", file, name)
			}
		}
	}
}

// TestConstructionLabelSQLSites (Wächter): Jede Funktion in internal/web, deren SQL IT-Geräte
// (it_assets) oder Messstellen (energy_meters) zusammen mit der Tabelle infrastructure liest
// („JOIN infrastructure“ oder assetPathExpr), ruft den Labeler auf, steht in constructionLabelSites
// oder mit Grund in constructionLabelSQLExempt. So fällt jede neue Ausgabe einer Anlage auf – auch
// außerhalb der Dateien von TestConstructionLabelSites (z. B. ein JSON-Feld wie in TimeITAssets).
//
// Erkannt werden (Korrekturrunde 1 zu Aufgabe 9, K9): Text-Literale der Funktion samt der
// Zeichenketten-Konstanten und -Variablen des Pakets, die sie beim Namen nennt; die Anlage über
// „JOIN infrastructure“, eine Teilabfrage nach dem Namen („name FROM infrastructure“),
// assetPathExpr oder infraPath.
// Grenzen (nicht erkannt, Sache der Schlussprüfung bzw. von Aufgabe 12): SQL in anderen Paketen
// (z. B. energie/store.go, Modul it), zusammengesetzte Namen über Hilfsfunktionen, die selbst kein
// SQL-Literal enthalten, und Abfragen über Sichten mit anderem Namen. „calls“ heißt nur, dass der
// Labeler in der Funktion vorkommt – nicht, dass jede Ausgabe ihn nutzt.
func TestConstructionLabelSQLSites(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	// Zeichenketten-Konstanten und -Variablen des Pakets (Name -> Text, klein)
	pkgStr := map[string]string{}
	parsed := map[string]*ast.File{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed[file] = f
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || (gd.Tok != token.CONST && gd.Tok != token.VAR) {
				continue
			}
			for _, sp := range gd.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					var b strings.Builder
					ast.Inspect(vs.Values[i], func(n ast.Node) bool {
						if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
							b.WriteString(strings.ToLower(lit.Value) + " ")
						}
						return true
					})
					if b.Len() > 0 {
						pkgStr[name.Name] = b.String()
					}
				}
			}
		}
	}
	for _, file := range files {
		f := parsed[file]
		if f == nil {
			continue
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var lits strings.Builder
			path, calls := false, false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.BasicLit:
					if x.Kind == token.STRING {
						lits.WriteString(strings.ToLower(x.Value) + " ")
					}
				case *ast.Ident:
					if v, ok := pkgStr[x.Name]; ok {
						lits.WriteString(v)
					}
				case *ast.CallExpr:
					if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "assetPathExpr" {
						path = true
					}
				case *ast.SelectorExpr:
					switch x.Sel.Name {
					case "constructionInfraLabel", "constructionLabeler":
						calls = true
					case "infraPath":
						path = true
					}
				}
				return true
			})
			sql := lits.String()
			if !(strings.Contains(sql, "it_assets") || strings.Contains(sql, "energy_meters")) ||
				!(path || strings.Contains(sql, "join infrastructure") || strings.Contains(sql, "name from infrastructure")) {
				continue
			}
			key := file + " " + fn.Name.Name
			seen[key] = true
			siteWhy := constructionLabelSites[file][fn.Name.Name] // mit Grund: gibt roh aus, ein anderer setzt die Anzeige
			why := constructionLabelSQLExempt[key]
			if !calls && strings.TrimSpace(siteWhy) == "" && strings.TrimSpace(why) == "" {
				t.Errorf("%s: liest die Anlage eines IT-Geräts bzw. einer Messstelle – Ausgabe über constructionLabeler oder mit Grund in constructionLabelSQLExempt", key)
			}
		}
	}
	for key := range constructionLabelSQLExempt {
		if !seen[key] {
			t.Errorf("%s aus constructionLabelSQLExempt liest keine Anlage (mehr) – Eintrag entfernen", key)
		}
	}
}
