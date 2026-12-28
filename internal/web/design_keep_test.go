package web

// Sperren und Kennungen beim Speichern im Designer (design_keep.go): mehrfach speichern ohne Neuladen, fehlende Angaben, Nachweis.

import (
	"encoding/json"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

func keepDef() document.Definition {
	el := func(text string, y float64, lock bool) protocol.Element {
		return protocol.Element{Type: protocol.ElText, Text: text, X: 1.2345, Y: y, W: 60, H: 6, Lock: lock}
	}
	return document.Definition{
		Format: document.Format{Size: "A4", Orientation: "P", W: 210, H: 297},
		Masters: []document.Master{
			{Key: "standard", Margin: 15, HeaderH: 10, FooterH: 10, Header: []protocol.Element{el("Kopf A", 0, false), el("Kopf B", 6, false)}, Footer: []protocol.Element{el("Fuß", 0, false)}},
			{Key: "zwei", Margin: 15, HeaderH: 10, FooterH: 10, Header: []protocol.Element{el("Kopf A", 0, false)}, Footer: []protocol.Element{}},
		},
		Pages: []document.Page{
			{Master: "standard", Body: []protocol.Element{el("frei 1", 0, false), el("fest 1", 10, true), el("frei 2", 20, false), el("fest 2", 30, true), el("fest 2", 30, true)}},
			{Master: "zwei", Body: []protocol.Element{el("frei 3", 0, false), el("fest 3", 10, true)}},
		},
	}
}

// keepClient: die Zeichenfläche – der Stand beim Öffnen, danach behält sie ihre Kennungen.
type keepClient struct {
	Pages   []keepPage   `json:"pages"`
	Masters []keepMaster `json:"masters"`
}
type keepPage struct {
	Body   []map[string]any `json:"body"`
	Master string           `json:"master"`
}
type keepMaster struct {
	Key    string           `json:"key"`
	From   string           `json:"from,omitempty"`
	Header []map[string]any `json:"header"`
	Footer []map[string]any `json:"footer"`
}

func keepOpen(t *testing.T, def document.Definition) *keepClient {
	t.Helper()
	conv := func(els []protocol.Element) []map[string]any {
		b, _ := json.Marshal(els)
		out := []map[string]any{}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	pages, masters := formKern(def)
	c := &keepClient{}
	for i, p := range pages {
		c.Pages = append(c.Pages, keepPage{Body: conv(p), Master: def.Pages[i].Master})
	}
	for i, m := range masters {
		c.Masters = append(c.Masters, keepMaster{Key: def.Masters[i].Key, Header: conv(m.header), Footer: conv(m.footer)})
	}
	return c
}

func keepSave(t *testing.T, doc *document.Document, old document.Definition, c *keepClient) document.Definition {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var in docSaveIn
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatal(err)
	}
	def, err := mergeDocCanvas(old, in)
	if err == nil {
		err = designApplyRules(doc, old, &def, in.formSaveIn)
	}
	if err != nil {
		t.Fatal(err)
	}
	return def
}

func keepJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// Nach dem Speichern lädt die Seite nicht neu: Die Fläche schickt beim zweiten Mal dieselben Kennungen. Gesperrte Objekte (in
// Ableitungen alle unveränderten) müssen auch dann wörtlich bleiben, wenn vorher etwas gelöscht, umsortiert oder eingefügt wurde.
func TestDesignKeepSaveTwice(t *testing.T) {
	company := &document.Document{Kind: string(document.KindProtocolMaintenance), Scope: document.ScopeCompany}
	derived := &document.Document{Kind: string(document.KindProtocolMaintenance), Scope: document.ScopeDepartment, BaseID: "basis"}
	steps := map[string]func(*keepClient){
		"unverändert":      func(*keepClient) {},
		"freies gelöscht":  func(c *keepClient) { c.Pages[0].Body = c.Pages[0].Body[1:] },
		"Doppel gelöscht":  func(c *keepClient) { b := c.Pages[0].Body; c.Pages[0].Body = append(b[:3:3], b[4]) },
		"umsortiert":       func(c *keepClient) { b := c.Pages[0].Body; b[0], b[1], b[3] = b[3], b[0], b[1] },
		"Seiten getauscht": func(c *keepClient) { c.Pages[0], c.Pages[1] = c.Pages[1], c.Pages[0] },
		"Seite entfernt":   func(c *keepClient) { c.Pages = c.Pages[1:] },
		"Kopf gelöscht":    func(c *keepClient) { c.Masters[0].Header = c.Masters[0].Header[1:] },
		"Gestaltung weg":   func(c *keepClient) { c.Masters = c.Masters[1:]; c.Pages[0].Master = "zwei" },
		"neues Objekt oben": func(c *keepClient) {
			n := map[string]any{"id": "oneu1", "type": "text", "text": "neu", "x": 0, "y": 0, "w": 9, "h": 5}
			c.Pages[0].Body = append([]map[string]any{n}, c.Pages[0].Body...)
		},
		"Seite kopiert": func(c *keepClient) {
			var body []map[string]any
			for i, o := range c.Pages[0].Body {
				n := map[string]any{}
				for k, v := range o {
					n[k] = v
				}
				delete(n, "lock")
				n["id"] = "okopie" + string(rune('a'+i))
				body = append(body, n)
			}
			c.Pages = []keepPage{c.Pages[0], {Body: body, Master: "standard"}, c.Pages[1]}
		},
	}
	want := map[string]string{} // Text -> wörtliches Objekt
	for _, p := range keepDef().Pages {
		for _, e := range p.Body {
			want[e.Text] = keepJSON(e)
		}
	}
	for _, m := range keepDef().Masters {
		for _, e := range append(append([]protocol.Element(nil), m.Header...), m.Footer...) {
			want[e.Text] = keepJSON(e)
		}
	}
	for _, ownIDs := range []bool{false, true} { // true: der alte Editor hat eigene, teils doppelte Kennungen hinterlassen
		for who, doc := range map[string]*document.Document{"Firmenvorlage": company, "Ableitung": derived} {
			for name, step := range steps {
				def := keepDef()
				w := want
				if ownIDs {
					w = map[string]string{}
					set := func(els []protocol.Element) {
						for i := range els {
							els[i].ID = "alt" + els[i].Text[len(els[i].Text)-1:]
							w[els[i].Text] = keepJSON(els[i])
						}
					}
					for i := range def.Pages {
						set(def.Pages[i].Body)
					}
					for i := range def.Masters {
						set(def.Masters[i].Header)
						set(def.Masters[i].Footer)
					}
				}
				c := keepOpen(t, def)
				step(c)
				one := keepSave(t, doc, def, c)
				two := keepSave(t, doc, one, c)
				three := keepSave(t, doc, two, c)
				label := who + ", " + name
				if ownIDs {
					label += " (eigene Kennungen)"
				}
				if keepJSON(one) != keepJSON(two) || keepJSON(two) != keepJSON(three) {
					t.Errorf("%s: erneutes Speichern ändert die Vorlage\n1: %s\n2: %s", label, keepJSON(one), keepJSON(two))
				}
				for _, p := range two.Pages {
					for _, e := range p.Body {
						if e.Lock && w[e.Text] != keepJSON(e) {
							t.Errorf("%s: „%s“ ist nicht wörtlich: %s", label, e.Text, keepJSON(e))
						}
						if doc == derived && e.Text != "neu" && !strings.HasPrefix(e.ID, "okopie") && w[e.Text] != keepJSON(e) {
							t.Errorf("%s: „%s“ weicht ungewollt ab: %s", label, e.Text, keepJSON(e))
						}
					}
				}
				locked := 0
				for i, p := range c.Pages {
					for j, o := range p.Body {
						if o["lock"] == true {
							locked++
							if !two.Pages[i].Body[j].Lock {
								t.Errorf("%s: Sperre von „%v“ verloren", label, o["text"])
							}
						}
					}
				}
				if locked == 0 {
					t.Errorf("%s: kein gesperrtes Objekt geprüft", label)
				}
				if doc == derived {
					for _, m := range two.Masters {
						for _, e := range append(append([]protocol.Element(nil), m.Header...), m.Footer...) {
							if w[e.Text] != keepJSON(e) {
								t.Errorf("%s: Kopf/Fuß „%s“ weicht ungewollt ab: %s", label, e.Text, keepJSON(e))
							}
						}
					}
				}
			}
		}
	}
}

// Eine Sperre geht nicht verloren, weil die Anfrage das Feld nicht nennt; aufgehoben wird sie nur ausdrücklich.
func TestDesignKeepLockNeedsExplicitFalse(t *testing.T) {
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance), Scope: document.ScopeCompany}
	def := keepDef()
	c := keepOpen(t, def)
	delete(c.Pages[0].Body[1], "lock")
	if got := keepSave(t, doc, def, c); !got.Pages[0].Body[1].Lock || got.Pages[0].Body[1].ID != "" {
		t.Errorf("fehlendes Feld hebt die Sperre auf: %+v", got.Pages[0].Body[1])
	}
	c.Pages[0].Body[1]["w"] = 44.0
	if got := keepSave(t, doc, def, c); !got.Pages[0].Body[1].Lock || got.Pages[0].Body[1].W != 44 {
		t.Errorf("geändert ohne Feld: %+v", got.Pages[0].Body[1])
	}
	c.Pages[0].Body[1]["lock"] = nil
	if got := keepSave(t, doc, def, c); !got.Pages[0].Body[1].Lock {
		t.Error("lock: null hebt die Sperre auf")
	}
	c.Pages[0].Body[1]["lock"] = false
	if got := keepSave(t, doc, def, c); got.Pages[0].Body[1].Lock {
		t.Error("die Firmenvorlage kann die Sperre nicht aufheben")
	}
	own := &document.Document{Kind: doc.Kind, Scope: document.ScopeDepartment, BaseID: "basis"}
	if got := keepSave(t, own, def, c); !got.Pages[0].Body[1].Lock {
		t.Error("eine Ableitung hebt die Sperre auf")
	}
}

// Sind Kopf und Fuß als Teil gesperrt, bleiben ihre Objekte bei der Übernahme wörtlich; der Nachweis prüft auch die Kennungen.
func TestDesignMigratePartLockKeepsIDs(t *testing.T) {
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance), Scope: document.ScopeCompany}
	def := keepDef()
	def.Locked = []string{document.LockMasters}
	res := designMigrateTry(doc, def)
	if res.Why != "" || len(res.Diffs) != 0 {
		t.Fatalf("Übernahme: %q %+v", res.Why, res.Diffs)
	}
	if keepJSON(res.Merged.Masters) != keepJSON(def.Masters) {
		t.Errorf("gesperrter Kopf verändert:\n%s\n%s", keepJSON(def.Masters), keepJSON(res.Merged.Masters))
	}
	if res.Merged.Pages[0].Body[0].ID == "" {
		t.Error("freie Objekte bekommen Kennungen")
	}
}

// Zweimal kopiert, bevor gespeichert wurde: Hintergrund und Schrift der ersten Vorlage gehen mit.
func TestMergeFramesCopyOfCopy(t *testing.T) {
	doc := &document.Document{Kind: string(document.KindProtocolMaintenance), Scope: document.ScopeCompany}
	def := keepDef()
	def.Masters[0].Bg = "#112233"
	def.Masters[0].Font = "sans"
	c := keepOpen(t, def)
	a, b := c.Masters[0], c.Masters[0]
	a.Key, a.From = "master-3", "standard"
	b.Key, b.From = "master-4", "master-3"
	c.Masters = append(c.Masters, a, b)
	c.Masters[1] = a // „zwei“ entfernt, eine Kopie von „standard“ trägt jetzt ihren Namen
	c.Masters[1].Key = "zwei"
	got := keepSave(t, doc, def, c)
	if m := got.Masters[1]; m.Bg != "#112233" {
		t.Errorf("Kopie unter dem Namen einer entfernten Gestaltung: %+v", m)
	}
	if m := got.Masters[3]; m.Bg != "#112233" || m.Font != "sans" {
		t.Errorf("Kopie der Kopie ohne Hintergrund/Schrift: %+v", m)
	}
}
