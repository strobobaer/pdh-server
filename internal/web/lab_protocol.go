package web

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-pdf/fpdf"
	"github.com/jackc/pgx/v5"

	"pdh/internal/core/lab"
	"pdh/internal/modules/attachments"
)

// Labor: Auswertung je Merkmal für Anzeige und Protokoll, PDF-Protokoll, Ablage am Auftrag und auf dem
// Netzlaufwerk des Plans (Muster: Wartungsprotokoll und Dokumentenablage).

// labFmtNum: Zahl in deutscher Schreibweise; fixed = genau decimals Nachkommastellen (berechnete Werte).
func labFmtNum(v float64, decimals int, fixed bool) string {
	var s string
	if fixed {
		s = strconv.FormatFloat(v, 'f', decimals, 64)
	} else {
		s = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return strings.Replace(s, ".", ",", 1)
}

func labFmtStat(v float64, decimals int) string {
	if decimals > 8 {
		decimals = 8
	}
	return strconv.FormatFloat(v, 'f', decimals, 64)
}

// labVerdictView: die Auswertung eines Merkmals, fertig zum Anzeigen und Drucken.
type labVerdictView struct {
	Name, Unit, Kind, Nominal, Lower, Upper string
	ModeLabel                               string
	Numeric                                 bool
	N                                       int
	Mean, Min, Max, S, Cp, Cpk              string
	ResultText, Class                       string
	Notes                                   []string
	Missing, Failed                         int
}

func labVerdictViews(o lab.Outcome) []labVerdictView {
	out := make([]labVerdictView, 0, len(o.Verdicts))
	for _, v := range o.Verdicts {
		f := v.Feature
		vv := labVerdictView{Name: f.Name, Unit: f.Unit, Kind: labKindLabels[f.Kind], Numeric: v.Numeric, Notes: v.Notes, Missing: v.Missing, Failed: v.Failed}
		opt := func(p *float64) string {
			if p == nil {
				return ""
			}
			return labFmtNum(*p, 0, false) // so, wie eingegeben (nicht auf die Anzeigestellen gerundet)
		}
		vv.Nominal, vv.Lower, vv.Upper = opt(f.Nominal), opt(f.Lower), opt(f.Upper)
		if f.Kind == lab.KindPassFail {
			vv.N = v.Checked
		}
		if v.Numeric {
			vv.ModeLabel = labModeLabels[v.Mode]
			st := v.Stats
			vv.N = st.N
			if st.N > 0 {
				d := f.Decimals + 1
				vv.Mean, vv.Min, vv.Max = labFmtNum(st.Mean, d, true), labFmtNum(st.Min, f.Decimals, true), labFmtNum(st.Max, f.Decimals, true)
			}
			if st.HasS {
				vv.S = labFmtNum(st.S, f.Decimals+1, true)
			}
			if st.HasCp {
				vv.Cp = labFmtNum(st.Cp, 2, true)
			}
			if st.HasCpk {
				vv.Cpk = labFmtNum(st.Cpk, 2, true)
			}
			if st.Note != "" && v.Mode == lab.ModeStats {
				vv.Notes = append(vv.Notes, st.Note)
			}
		}
		switch {
		case f.Kind == lab.KindText:
			vv.ResultText, vv.Class = "–", ""
		case v.OK == nil:
			vv.ResultText, vv.Class = "unvollständig", "b-amber"
		case *v.OK:
			vv.ResultText, vv.Class = "i.O.", "b-green"
		default:
			vv.ResultText, vv.Class = "n.i.O.", "b-red"
		}
		out = append(out, vv)
	}
	return out
}

// labCleanSubfolder macht aus der Eingabe einen Unterordner ohne Ausbrüche: Schrägstriche beider Art
// trennen, leere Teile und „.“ entfallen, „..“ ist ein Fehler, jeder Teil wird dateinamensicher.
func labCleanSubfolder(s string) (string, error) {
	var parts []string
	for _, p := range strings.Split(strings.ReplaceAll(s, `\`, "/"), "/") {
		p = strings.TrimSpace(p)
		switch p {
		case "", ".":
			continue
		case "..":
			return "", errors.New("Der Unterordner darf nicht „..“ enthalten")
		}
		if p = driveSafeName(p); p != "" {
			parts = append(parts, p)
		}
	}
	out := strings.Join(parts, "/")
	if len([]rune(out)) > 200 {
		return "", errors.New("Der Unterordner ist zu lang (höchstens 200 Zeichen)")
	}
	return out, nil
}

// labCopyToDrive legt die Datei im Unterordner des Plans auf dem Netzlaufwerk ab. Nicht erreichbar oder
// nicht beschreibbar ergibt einen Fehler mit dem Grund; das Protokoll am Auftrag bleibt davon unberührt.
func (h *Handler) labCopyToDrive(ctx context.Context, driveID, subfolder, name, abs string) (string, error) {
	d, err := h.loadDrive(ctx, driveID)
	if err != nil {
		return "", errors.New("Das Netzlaufwerk des Plans gibt es nicht mehr")
	}
	d.probe(mountPoints())
	switch {
	case !d.Mounted:
		return d.Name, errors.New("Das Netzlaufwerk „" + d.Name + "“ ist nicht eingebunden")
	case !d.Writable:
		why := d.WriteErr
		if why == "" {
			why = "es ist nur lesend eingebunden"
		}
		return d.Name, errors.New("Auf das Netzlaufwerk „" + d.Name + "“ kann nicht geschrieben werden: " + why)
	}
	sub, err := labCleanSubfolder(subfolder)
	if err != nil {
		return d.Name, err
	}
	dir := filepath.Join(d.Path(), filepath.FromSlash(sub))
	if err := copyFileUnique(abs, dir, name); err != nil {
		return d.Name, errors.New("Die Kopie auf das Netzlaufwerk „" + d.Name + "“ ist gescheitert")
	}
	return d.Name, nil
}

// labProtocol: alles, was das PDF braucht.
type labProtocol struct {
	Company, Address, Logo string
	O                      labOrderRec
	Features               []lab.Feature
	Cells                  map[string][]lab.Cell
	Gauge                  map[string][]string
	Verdicts               []labVerdictView
	Testers                []string
	Created                time.Time
}

func (h *Handler) loadLabProtocol(ctx context.Context, tx pgx.Tx, o labOrderRec) (*labProtocol, error) {
	feats, err := loadLabFeatures(ctx, tx, "lab_order_features", "order_id", o.ID)
	if err != nil {
		return nil, err
	}
	vs, err := loadLabValues(ctx, tx, o.ID, feats, o.Pieces)
	if err != nil {
		return nil, err
	}
	out := lab.Evaluate(feats, o.Pieces, vs.Cells, o.EvalMode, o.MinCpk)
	p := &labProtocol{O: o, Features: feats, Cells: vs.Cells, Gauge: vs.Gauge, Verdicts: labVerdictViews(out), Created: time.Now()}
	p.Company = h.branding().AppName
	if cp := h.company(ctx); cp.Name != "" {
		p.Company, p.Address = cp.Name, companyAddressLine(cp)
	}
	p.Logo = h.exportLogoFile()
	rows, err := tx.Query(ctx, `SELECT DISTINCT TRIM(u.first_name || ' ' || u.last_name) FROM lab_values v JOIN users u ON u.id = v.updated_by
		WHERE v.order_id = $1::uuid AND v.source <> 'calc' ORDER BY 1`, o.ID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil && n != "" {
				p.Testers = append(p.Testers, n)
			}
		}
	}
	return p, nil
}

// renderLabProtocolPDF baut das Protokoll (A4 quer): Kopfdaten, Auswertung je Merkmal, Werte je Stück,
// Messmittel.
func renderLabProtocolPDF(p *labProtocol) ([]byte, error) {
	pdf := fpdf.New("L", "mm", "A4", "")
	tr := pdf.UnicodeTranslatorFromDescriptor("cp1252")
	const left, right, top = 15.0, 15.0, 12.0
	pdf.SetMargins(left, top, right)
	pdf.SetAutoPageBreak(true, 18)
	pageW, pageH := pdf.GetPageSize()
	contentW := pageW - left - right
	pdf.AliasNbPages("{nb}")
	o := p.O

	pdf.SetHeaderFunc(func() {
		y := top
		logoH := 0.0
		if p.Logo != "" {
			if w, h := imageSize(p.Logo); h > 0 {
				hmm := 12.0
				wmm := float64(w) * hmm / float64(h)
				if wmm > 50 {
					wmm, hmm = 50, 50*float64(h)/float64(w)
				}
				if pdfImage(pdf, p.Logo, left, y, wmm, hmm) {
					logoH = hmm
				}
			}
		}
		pdf.SetXY(left, y)
		pdf.SetFont("Helvetica", "B", 15)
		pdf.SetTextColor(20, 20, 20)
		pdf.CellFormat(contentW, 7, tr("Prüfprotokoll "+o.Number), "", 1, "R", false, 0, "")
		pdf.SetFont("Helvetica", "", 9)
		pdf.SetTextColor(90, 90, 90)
		sub := p.Company
		if p.Address != "" {
			sub += " · " + p.Address
		}
		pdf.CellFormat(contentW, 5, tr(sub), "", 1, "R", false, 0, "")
		lineY := max(y+14, pdf.GetY()+1, y+logoH+2)
		pdf.SetDrawColor(200, 200, 200)
		pdf.Line(left, lineY, pageW-right, lineY)
		pdf.SetY(lineY + 3)
		pdf.SetTextColor(20, 20, 20)
	})
	pdf.SetFooterFunc(func() {
		pdf.SetY(-12)
		pdf.SetFont("Helvetica", "", 8)
		pdf.SetTextColor(120, 120, 120)
		pdf.CellFormat(contentW/2, 5, tr(o.Number+" · erstellt "+p.Created.In(workLocation).Format("02.01.2006 15:04")), "", 0, "L", false, 0, "")
		pdf.CellFormat(contentW/2, 5, tr(fmt.Sprintf("Seite %d von {nb}", pdf.PageNo())), "", 1, "R", false, 0, "")
	})
	pdf.AddPage()

	section := func(title string) {
		if pdf.GetY() > pageH-45 {
			pdf.AddPage()
		}
		pdf.Ln(3)
		pdf.SetFont("Helvetica", "B", 11)
		pdf.SetTextColor(20, 20, 20)
		pdf.CellFormat(contentW, 7, tr(title), "B", 1, "L", false, 0, "")
		pdf.Ln(2)
	}

	// ── Kopfdaten ──
	pdf.SetFont("Helvetica", "B", 13)
	pdf.MultiCell(contentW, 6, tr(o.Title), "", "L", false)
	pdf.Ln(1)
	mode := labModeLabels[o.EvalMode]
	if o.EvalMode == lab.ModeStats {
		mode += ", Mindest-Cpk " + labFmtNum(o.MinCpk, 0, false)
	}
	result := labResultLabels[o.Result]
	if result == "" {
		result = "–"
	}
	kv := [][2]string{
		{"Prüfplan", o.PlanName}, {"Anlage", o.InfraPath}, {"Charge / Auftrag", o.Charge}, {"Stücke", strconv.Itoa(o.Pieces)},
		{"Auswertung", mode}, {"Ergebnis", result},
	}
	if o.FourEyes && o.ProposedBy != "" {
		kv = append(kv, [2]string{"Bewertung vorgeschlagen", o.ProposedBy + ", " + o.ProposedText()})
	}
	if o.EvaluatedBy != "" {
		who := "Bewertet"
		if o.FourEyes {
			who = "Freigegeben"
		}
		kv = append(kv, [2]string{who, o.EvaluatedBy + ", " + o.EvaluatedText()})
	}
	if len(p.Testers) > 0 {
		kv = append(kv, [2]string{"Prüfer (Werte erfasst)", strings.Join(p.Testers, ", ")})
	}
	for _, e := range kv {
		if e[1] == "" {
			continue
		}
		pdf.SetFont("Helvetica", "B", 9)
		pdf.CellFormat(48, 5.2, tr(e[0]), "", 0, "L", false, 0, "")
		pdf.SetFont("Helvetica", "", 9)
		pdf.MultiCell(contentW-48, 5.2, tr(e[1]), "", "L", false)
	}
	if o.Result == "nok" {
		pdf.Ln(1)
		pdf.SetFont("Helvetica", "B", 10)
		pdf.SetTextColor(180, 30, 30)
		pdf.CellFormat(contentW, 6, tr("Ergebnis: nicht in Ordnung (n.i.O.)"), "", 1, "L", false, 0, "")
		pdf.SetTextColor(20, 20, 20)
	}

	// ── Auswertung je Merkmal ──
	section("Auswertung je Merkmal")
	heads := []string{"Merkmal", "Einheit", "Soll", "Untere Gr.", "Obere Gr.", "Auswertung", "n", "Mittelwert", "Min", "Max", "s", "Cp", "Cpk", "Ergebnis"}
	widths := []float64{44, 14, 16, 17, 17, 36, 8, 20, 17, 17, 16, 13, 13, 29}
	drawHead := func() {
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetFillColor(235, 235, 235)
		for i, h := range heads {
			pdf.CellFormat(widths[i], 6, tr(h), "1", 0, "C", true, 0, "")
		}
		pdf.Ln(-1)
	}
	drawHead()
	for _, v := range p.Verdicts {
		if pdf.GetY() > pageH-30 {
			pdf.AddPage()
			drawHead()
		}
		pdf.SetFont("Helvetica", "", 8)
		fill := v.ResultText == "n.i.O."
		if fill {
			pdf.SetFillColor(252, 225, 225)
		}
		row := []string{v.Name, v.Unit, v.Nominal, v.Lower, v.Upper, v.ModeLabel, "", v.Mean, v.Min, v.Max, v.S, v.Cp, v.Cpk, v.ResultText}
		if v.Numeric {
			row[6] = strconv.Itoa(v.N)
		}
		for i, c := range row {
			align := "R"
			if i == 0 || i == 1 || i == 5 || i == 13 {
				align = "L"
			}
			pdf.CellFormat(widths[i], 5.5, tr(fitPDF(pdf, c, widths[i]-1.5)), "1", 0, align, fill, 0, "")
		}
		pdf.Ln(-1)
		for _, n := range v.Notes {
			pdf.SetFont("Helvetica", "I", 7.5)
			pdf.SetTextColor(90, 90, 90)
			pdf.CellFormat(contentW, 4, tr("Hinweis zu "+v.Name+": "+n), "", 1, "L", false, 0, "")
			pdf.SetTextColor(20, 20, 20)
		}
	}

	// ── Werte je Stück ──
	section("Werte je Stück")
	const perBlock = 8
	for start := 0; start < len(p.Features); start += perBlock {
		end := min(start+perBlock, len(p.Features))
		block := p.Features[start:end]
		colW := min(32.0, (contentW-14)/float64(len(block)))
		if pdf.GetY() > pageH-40 {
			pdf.AddPage()
		}
		pdf.SetFont("Helvetica", "B", 8)
		pdf.SetFillColor(235, 235, 235)
		pdf.CellFormat(14, 6, tr("Stück"), "1", 0, "C", true, 0, "")
		for _, f := range block {
			t := f.Name
			if f.Unit != "" {
				t += " [" + f.Unit + "]"
			}
			pdf.CellFormat(colW, 6, tr(fitPDF(pdf, t, colW-1.5)), "1", 0, "C", true, 0, "")
		}
		pdf.Ln(-1)
		for pc := 0; pc < o.Pieces; pc++ {
			if pdf.GetY() > pageH-24 {
				pdf.AddPage()
			}
			pdf.SetFont("Helvetica", "", 8)
			pdf.SetFillColor(255, 255, 255)
			pdf.CellFormat(14, 5.2, strconv.Itoa(pc+1), "1", 0, "C", false, 0, "")
			for _, f := range block {
				c := p.Cells[f.Key][pc]
				txt, bad := "", false
				switch {
				case c.Num != nil:
					txt = labFmtNum(*c.Num, f.Decimals, f.Kind == lab.KindCalc)
					bad = !lab.Within(*c.Num, f.Lower, f.Upper)
				case c.OK != nil:
					txt, bad = "i.O.", !*c.OK
					if bad {
						txt = "n.i.O."
					}
				case c.Err != "":
					txt, bad = "Fehler", true
				default:
					txt = c.Raw
				}
				if bad {
					pdf.SetFillColor(252, 225, 225)
				}
				pdf.CellFormat(colW, 5.2, tr(fitPDF(pdf, txt, colW-1.5)), "1", 0, "R", bad, 0, "")
				if bad {
					pdf.SetFillColor(255, 255, 255)
				}
			}
			pdf.Ln(-1)
		}
		pdf.Ln(3)
	}

	// ── Messmittel ──
	var gl []string
	for _, f := range p.Features {
		seen := map[string][]string{}
		var nums []string
		for i, g := range p.Gauge[f.Key] {
			if g != "" {
				if _, ok := seen[g]; !ok {
					nums = append(nums, g)
				}
				seen[g] = append(seen[g], strconv.Itoa(i+1))
			}
		}
		switch {
		case len(nums) == 1:
			gl = append(gl, f.Name+": "+nums[0])
		case len(nums) > 1: // verschiedene Messmittel: je Stück aufführen
			parts := make([]string, 0, len(nums))
			for _, g := range nums {
				parts = append(parts, g+" (Stück "+strings.Join(seen[g], ", ")+")")
			}
			gl = append(gl, f.Name+": "+strings.Join(parts, "; "))
		}
	}
	if len(gl) > 0 {
		section("Verwendete Messmittel")
		pdf.SetFont("Helvetica", "", 9)
		for _, l := range gl {
			pdf.MultiCell(contentW, 5, tr(l), "", "L", false)
		}
	}
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const msgLabProtocolEarly = "Das Protokoll gibt es erst, wenn der Auftrag bewertet (bei Vier-Augen-Freigabe: freigegeben) ist."

func labProtocolName(o labOrderRec) string {
	return "Prüfprotokoll " + o.Number + " " + time.Now().In(workLocation).Format("2006-01-02") + ".pdf"
}

// LabProtocolPreview: GET /lab/{id}/protocol – Vorschau des Protokolls (printRoute), abgelegt wird nichts. „Am Auftrag
// ablegen“ schickt LabProtocolWeb.
func (h *Handler) LabProtocolPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabRelease, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	ctx := r.Context()
	fail := func(err error) {
		componentLog("labor").Error().Err(err).Msg("protokoll-vorschau")
		labBack(w, r, id, "protocol", "", "Das Protokoll konnte nicht erzeugt werden.")
	}
	tx, err := h.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		fail(err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	o, err := loadLabOrderTx(ctx, tx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if o.Status != "done" {
		labBack(w, r, id, "protocol", "", msgLabProtocolEarly)
		return
	}
	o.InfraPath = infraPathByID(h.infraTreeFor(r))[o.InfraID]
	p, err := h.loadLabProtocol(ctx, tx, o)
	if err != nil {
		fail(err)
		return
	}
	data, err := renderLabProtocolPDF(p)
	if err == nil {
		data, err = stampPDF(ctx, data, printDraftMark)
	}
	if err != nil {
		fail(err)
		return
	}
	if run := printRunOf(r); run != nil {
		stored, err := labProtocolStored(ctx, tx, id, p.stand())
		if err != nil {
			fail(err)
			return
		}
		if stored {
			run.note = msgLabProtocolKept
		} else {
			old, err := labProtocolUnknown(ctx, tx, id)
			if err != nil {
				fail(err)
				return
			}
			run.note = "Dieses Protokoll ist noch nicht am Auftrag abgelegt. Bis dahin trägt jede Seite den Aufdruck „Entwurf“."
			run.deposit = &printDeposit{Action: "/lab/" + id + "/protocol", Label: "Am Auftrag ablegen", Stand: p.stand()}
			if old {
				run.note, run.deposit.Confirm = msgLabProtocolOld, "Trotzdem noch einmal ablegen"
			}
		}
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": printDraftMark + " " + labProtocolName(o)}))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// stand: Prüfsumme der Angaben im Protokoll, ohne den Zeitpunkt der Ausgabe (Urteile folgen aus den Werten).
func (p *labProtocol) stand() string {
	return dataStand(p.Company, p.Address, p.O, p.Features, p.Cells, p.Gauge, p.Testers)
}

const (
	msgLabProtocolKept = "Dieses Protokoll ist schon am Auftrag abgelegt, seitdem hat sich nichts geändert. Ohne den Aufdruck „Entwurf“ druckst du es aus der abgelegten Datei am Auftrag, Reiter „Protokoll“."
	msgLabProtocolSame = "Dieses Protokoll ist schon am Auftrag abgelegt, seitdem hat sich nichts geändert. Es wurde keine zweite Datei angelegt."
	msgLabProtocolOld  = "Am Auftrag liegt schon ein früher abgelegtes Protokoll. Ob es denselben Inhalt hat, kann das PDH nicht feststellen – bitte zuerst dort nachsehen (Reiter „Protokoll“)."
)

// labProtocolUnknown: Das jüngste Protokoll am Auftrag stammt aus der Zeit, als der Stand noch nicht im Pfad stand.
func labProtocolUnknown(ctx context.Context, tx pgx.Tx, id string) (old bool, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE((SELECT filepath !~ '-[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9a-f]{32}-[0-9a-f]+\.pdf$' FROM attachments
		WHERE ref_type = $1 AND ref_id = $2::uuid AND doc_kind = 'protocol' ORDER BY created_at DESC, id DESC LIMIT 1), false)`, refLabOrder, id).Scan(&old)
	return old, err
}

// labProtocolStored: Liegt am Auftrag schon ein Protokoll mit genau diesem Stand? Der Stand steht im Dateipfad.
func labProtocolStored(ctx context.Context, tx pgx.Tx, id, stand string) (ok bool, err error) {
	err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM attachments WHERE ref_type = $1 AND ref_id = $2::uuid AND doc_kind = 'protocol'
		AND strpos(filepath, $3) > 0)`, refLabOrder, id, "-"+stand+"-").Scan(&ok)
	return ok && stand != "", err
}

// LabProtocolWeb: POST /lab/{id}/protocol – PDF-Protokoll erzeugen, am Auftrag ablegen und auf das Netzlaufwerk des Plans
// kopieren. Kommt aus der Vorschau (job = Kennung, abgelegt wird je Kennung einmal); ohne Kennung führt der Weg dorthin.
// Nur für einen bewerteten (bei Vier-Augen: freigegebenen) Auftrag.
func (h *Handler) LabProtocolWeb(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !bareUUIDRe.MatchString(id) || h.db == nil || !h.labCan(r, permLabRelease, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	if printJobOf(r) == "" {
		http.Redirect(w, r, "/lab/"+id+"/protocol", http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), depositLimit) // kürzer als printLostAge
	defer cancel()
	ticket, state, err := h.printDepositClaim(ctx, r)
	switch {
	case err != nil:
		labBack(w, r, id, "protocol", "", plainErr(err))
		return
	case state != printStateNew:
		if msg, ok := depositAnswer(state); ok {
			labBack(w, r, id, "protocol", msg, "")
		} else {
			labBack(w, r, id, "protocol", "", msg)
		}
		return
	}
	stored := false // erst nach dem Ablegen verbraucht: nach einem Fehler geht dieselbe Vorschau noch einmal
	defer func() {
		if !stored {
			h.printSettle(ticket, printStateNew, "")
		}
	}()
	// Zustand, Werte und Freigabe unter einer Teilsperre des Auftrags lesen: Wieder öffnen, Werte ändern
	// und Löschen (alle mit FOR UPDATE) warten, bis das Protokoll abgelegt ist; eine zweite Ablage ebenso.
	tx, err := h.db.Begin(ctx)
	if err != nil {
		labBack(w, r, id, "protocol", "", plainErr(err))
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM lab_orders WHERE id = $1::uuid FOR NO KEY UPDATE`, id); err != nil {
		labBack(w, r, id, "protocol", "", plainErr(err))
		return
	}
	if !h.labCan(r, permLabRelease, id) {
		http.Error(w, "Keine Berechtigung", http.StatusForbidden)
		return
	}
	o, err := loadLabOrderTx(ctx, tx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if o.Status != "done" {
		labBack(w, r, id, "protocol", "", msgLabProtocolEarly)
		return
	}
	o.InfraPath = infraPathByID(h.infraTreeFor(r))[o.InfraID]
	p, err := h.loadLabProtocol(ctx, tx, o)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("protokolldaten laden")
		labBack(w, r, id, "protocol", "", "Die Daten für das Protokoll konnten nicht geladen werden.")
		return
	}
	if standStale(r, p.stand()) {
		labBack(w, r, id, "protocol", "", msgDepositStale)
		return
	}
	switch same, err := labProtocolStored(ctx, tx, id, p.stand()); {
	case err != nil:
		labBack(w, r, id, "protocol", "", plainErr(err))
		return
	case same:
		labBack(w, r, id, "protocol", msgLabProtocolSame, "")
		return
	}
	switch old, err := labProtocolUnknown(ctx, tx, id); {
	case err != nil:
		labBack(w, r, id, "protocol", "", plainErr(err))
		return
	case old && r.PostFormValue(depositAgain) != "1":
		labBack(w, r, id, "protocol", "", msgLabProtocolOld)
		return
	}
	data, err := renderLabProtocolPDF(p)
	if err != nil {
		componentLog("labor").Error().Err(err).Msg("protokoll-pdf")
		labBack(w, r, id, "protocol", "", "Das Protokoll konnte nicht erzeugt werden.")
		return
	}
	uid := getUser(r).ID
	day := time.Now().In(workLocation).Format("2006-01-02")
	name := labProtocolName(o)
	rel := filepath.Join(refLabOrder, id, "protokoll-"+strings.ToLower(o.Number)+"-"+day+"-"+p.stand()+"-"+randomHex(4)+".pdf")
	abs := filepath.Join(attachments.UploadDir, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		componentLog("labor").Error().Err(err).Msg("protokoll-ordner")
		labBack(w, r, id, "protocol", "", "Das Protokoll konnte nicht abgelegt werden.")
		return
	}
	if err := os.WriteFile(abs, data, 0o644); err != nil {
		componentLog("labor").Error().Err(err).Msg("protokoll schreiben")
		labBack(w, r, id, "protocol", "", "Das Protokoll konnte nicht abgelegt werden.")
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO attachments (id, ref_type, ref_id, filename, filepath, mimetype, size_bytes, caption, created_by, doc_kind)
		VALUES (pdh_uuid_v7(), $1, $2::uuid, $3, $4, 'application/pdf', $5, $6, NULLIF($7,'')::uuid, 'protocol')`,
		refLabOrder, id, name, filepath.ToSlash(rel), len(data), "Prüfprotokoll "+o.Number, uid); err != nil {
		_ = os.Remove(abs)
		componentLog("labor").Error().Err(err).Msg("protokoll-anhang")
		labBack(w, r, id, "protocol", "", "Das Protokoll konnte nicht abgelegt werden.")
		return
	}
	if err = printDepositIn(ctx, tx, ticket); err == nil {
		if err = tx.Commit(ctx); err != nil { // ohne klare Antwort erst nachsehen, bevor etwas weggeräumt wird
			switch done, sure := h.printDeposited(ticket); {
			case done:
				err = nil
			case !sure:
				stored = true // Datei und Auftrag bleiben; ein neuer Versuch klärt es
				componentLog("labor").Error().Err(err).Str("datei", rel).Msg("unklar, ob das protokoll abgelegt ist")
				labBack(w, r, id, "protocol", "", "Es ist unklar, ob das Protokoll abgelegt wurde. Bitte in ein paar Minuten in der Liste nachsehen.")
				return
			}
		}
	}
	if err != nil {
		_ = os.Remove(abs)
		componentLog("labor").Error().Err(err).Msg("protokoll-anhang abschließen")
		labBack(w, r, id, "protocol", "", "Das Protokoll konnte nicht abgelegt werden.")
		return
	}
	stored = true
	msg := "Protokoll erzeugt und am Auftrag abgelegt"
	history := "Prüfprotokoll (PDF) erzeugt"
	if o.DriveID != "" {
		drive, cerr := h.labCopyToDrive(ctx, o.DriveID, o.DriveSub, name, abs)
		if cerr != nil {
			componentLog("labor").Warn().Err(cerr).Msg("protokoll auf netzlaufwerk")
			msg += " – " + cerr.Error() + ". Es liegt nur am Auftrag."
			history += " (Kopie auf das Netzlaufwerk gescheitert)"
		} else {
			_, _ = h.db.Exec(ctx, `UPDATE attachments SET drive_copied_at = NOW() WHERE ref_type = $1 AND ref_id = $2::uuid AND filepath = $3`, refLabOrder, id, filepath.ToSlash(rel))
			msg += " und auf das Netzlaufwerk „" + drive + "“ kopiert"
			history += " und auf das Netzlaufwerk „" + drive + "“ kopiert"
		}
	}
	h.addHistory(ctx, labOrderRef, id, "protocol", "", "", "", history, uid)
	http.Redirect(w, r, "/lab/"+id+"?tab=protocol&msg="+url.QueryEscape(msg), http.StatusSeeOther)
}
