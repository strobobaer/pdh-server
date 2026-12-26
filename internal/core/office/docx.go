package office

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

const (
	nsW = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
		`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"`
	xmlHead  = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	relBase  = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	ctWord   = "application/vnd.openxmlformats-officedocument.wordprocessingml."
	emuPerMM = 36000
)

func twips(mm float64) int { return int(mm*1440/25.4 + 0.5) }

// docxPart: ein XML-Teil mit seinen Bildbeziehungen.
type docxPart struct {
	b    strings.Builder
	rels strings.Builder
	w    *docxWriter
	seen map[string]bool // Bildbeziehungen, die dieses Teil schon hat
	// section schließt den laufenden Abschnitt ab und beginnt den nächsten mit diesem Kopf und Fuß (nur im Textteil).
	section func(Frame)
}

type docxWriter struct {
	media  [][]byte
	names  []string
	byData map[[32]byte]string // gleiche Bytes = dieselbe Mediendatei
	exts   map[string]bool
	nextID int
}

func esc(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(xmlText(s)))
	return b.String()
}

func (p *docxPart) image(img *Image, maxW float64) {
	w, h := img.W, img.H
	if maxW > 0 && w > maxW {
		w, h = maxW, h*maxW/w
	}
	p.w.nextID++
	id := p.w.nextID
	sum := sha256.Sum256(img.Data)
	name, ok := p.w.byData[sum]
	if !ok {
		name = fmt.Sprintf("image%d.%s", id, img.Ext)
		p.w.byData[sum] = name
		p.w.media, p.w.names = append(p.w.media, img.Data), append(p.w.names, name)
		p.w.exts[img.Ext] = true
	}
	rid := strings.TrimSuffix(name, "."+img.Ext)
	rid = "img" + strings.TrimPrefix(rid, "image")
	if !p.seen[rid] {
		if p.seen == nil {
			p.seen = map[string]bool{}
		}
		p.seen[rid] = true
		fmt.Fprintf(&p.rels, `<Relationship Id="%s" Type="%simage" Target="media/%s"/>`, rid, relBase, name)
	}
	cx, cy := int(w*emuPerMM), int(h*emuPerMM)
	fmt.Fprintf(&p.b, `<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="Bild %d"/>`+
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic><pic:nvPicPr><pic:cNvPr id="%d" name="%s"/><pic:cNvPicPr/></pic:nvPicPr>`+
		`<pic:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill><pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm>`+
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`,
		cx, cy, id, id, id, name, rid, cx, cy)
}

func (p *docxPart) para(x Para, pageBreak bool, maxW float64) {
	p.b.WriteString("<w:p><w:pPr>")
	if pageBreak {
		p.b.WriteString("<w:pageBreakBefore/>")
	}
	p.b.WriteString(`<w:spacing w:before="0" w:after="0"/>`)
	switch x.Align {
	case "C":
		p.b.WriteString(`<w:jc w:val="center"/>`)
	case "R":
		p.b.WriteString(`<w:jc w:val="right"/>`)
	}
	p.b.WriteString("</w:pPr>")
	if x.Image != nil {
		p.image(x.Image, maxW)
	}
	if x.Text != "" {
		p.runs(x)
	}
	p.b.WriteString("</w:p>")
}

func (p *docxPart) runs(x Para) {
	size := x.Size
	if size == 0 {
		size = 9.5
	}
	var rpr strings.Builder
	rpr.WriteString("<w:rPr>")
	if x.Bold {
		rpr.WriteString("<w:b/>")
	}
	if x.Italic {
		rpr.WriteString("<w:i/>")
	}
	if g := x.Gray; g > 0 && g < 256 {
		fmt.Fprintf(&rpr, `<w:color w:val="%02X%02X%02X"/>`, g, g, g)
	}
	fmt.Fprintf(&rpr, `<w:sz w:val="%d"/></w:rPr>`, int(size*2+0.5))
	open := "<w:r>" + rpr.String()
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			p.b.WriteString(open + `<w:t xml:space="preserve">` + esc(buf.String()) + "</w:t></w:r>")
			buf.Reset()
		}
	}
	field := func(instr string) {
		flush()
		p.b.WriteString(`<w:fldSimple w:instr=" ` + instr + ` ">` + open + "<w:t>1</w:t></w:r></w:fldSimple>")
	}
	for _, r := range x.Text {
		switch string(r) {
		case PageToken:
			field("PAGE")
		case PagesToken:
			field("NUMPAGES")
		case "\n":
			flush()
			p.b.WriteString(open + "<w:br/></w:r>")
		case "\t":
			flush()
			p.b.WriteString(open + "<w:tab/></w:r>")
		default:
			buf.WriteRune(r)
		}
	}
	flush()
}

func (p *docxPart) table(t *Table, contentW float64) {
	if len(t.Widths) == 0 || len(t.Rows) == 0 {
		return
	}
	sum := 0.0
	for _, w := range t.Widths {
		sum += w
	}
	f := 1.0
	if sum > contentW {
		f = contentW / sum
	}
	fmt.Fprintf(&p.b, `<w:tbl><w:tblPr><w:tblW w:w="%d" w:type="dxa"/>`, twips(sum*f))
	border := "nil"
	if t.Grid {
		border = "single"
	}
	p.b.WriteString("<w:tblBorders>")
	for _, side := range []string{"top", "left", "bottom", "right", "insideH", "insideV"} {
		fmt.Fprintf(&p.b, `<w:%s w:val="%s" w:sz="4" w:space="0" w:color="999999"/>`, side, border)
	}
	p.b.WriteString(`</w:tblBorders><w:tblLayout w:type="fixed"/><w:tblCellMar><w:left w:w="57" w:type="dxa"/><w:right w:w="57" w:type="dxa"/></w:tblCellMar></w:tblPr><w:tblGrid>`)
	for _, w := range t.Widths {
		fmt.Fprintf(&p.b, `<w:gridCol w:w="%d"/>`, twips(w*f))
	}
	p.b.WriteString("</w:tblGrid>")
	for _, row := range t.Rows {
		p.b.WriteString("<w:tr>")
		if row.Head {
			p.b.WriteString("<w:trPr><w:tblHeader/></w:trPr>")
		}
		col := 0
		cells := row.Cells
		for col < len(t.Widths) {
			var c Cell
			if len(cells) > 0 {
				c, cells = cells[0], cells[1:]
			}
			span := min(max(c.Span, 1), len(t.Widths)-col)
			w := 0.0
			for _, x := range t.Widths[col : col+span] {
				w += x * f
			}
			col += span
			fmt.Fprintf(&p.b, `<w:tc><w:tcPr><w:tcW w:w="%d" w:type="dxa"/>`, twips(w))
			if span > 1 {
				fmt.Fprintf(&p.b, `<w:gridSpan w:val="%d"/>`, span)
			}
			if c.Fill != "" {
				fmt.Fprintf(&p.b, `<w:shd w:val="clear" w:color="auto" w:fill="%s"/>`, esc(c.Fill))
			}
			p.b.WriteString("</w:tcPr>")
			for _, x := range c.Paras {
				p.para(x, false, w-2)
			}
			if len(c.Paras) == 0 {
				p.para(Para{}, false, 0)
			}
			p.b.WriteString("</w:tc>")
		}
		p.b.WriteString("</w:tr>")
	}
	p.b.WriteString("</w:tbl>")
}

func (p *docxPart) blocks(list []Block, contentW float64) {
	lastTable, brk := false, false
	for _, b := range list {
		switch {
		case b.Sheet != "" && b.Frame != nil && p.section != nil:
			p.section(*b.Frame) // der Abschnittswechsel beginnt selbst eine neue Seite
			brk, lastTable = false, false
		case b.Sheet != "":
			brk = p.b.Len() > 0
		case b.Table != nil:
			if brk {
				p.para(Para{Size: 1}, true, 0)
				brk = false
			} else if lastTable { // Word verschmilzt sonst benachbarte Tabellen
				p.para(Para{Size: 4}, false, 0)
			}
			p.table(b.Table, contentW)
			lastTable = true
		case b.Para != nil:
			p.para(*b.Para, brk, contentW)
			brk, lastTable = false, false
		}
	}
	if lastTable || p.b.Len() == 0 {
		p.para(Para{Size: 2}, false, 0)
	}
}

// Docx baut die Word-Datei.
func Docx(d *Doc) ([]byte, error) {
	w := &docxWriter{exts: map[string]bool{}, byData: map[[32]byte]string{}}
	pageW, pageH := d.pageSize()
	contentW := pageW - 2*d.margin()
	orient := ""
	if d.Landscape {
		orient = ` w:orient="landscape"`
	}

	// Je Abschnitt ein Kopf- und ein Fußteil (header1, footer1, header2 …).
	var heads, feet []*docxPart
	addFrame := func(f Frame) {
		head, foot := &docxPart{w: w}, &docxPart{w: w}
		head.blocks(f.Header, contentW)
		foot.blocks(f.Footer, contentW)
		heads, feet = append(heads, head), append(feet, foot)
	}
	partNo := func(i int) string {
		if i == 0 {
			return ""
		}
		return strconv.Itoa(i + 1)
	}
	sectPr := func() string {
		n := partNo(len(heads) - 1)
		return `<w:sectPr><w:headerReference w:type="default" r:id="rHeader` + n + `"/><w:footerReference w:type="default" r:id="rFooter` + n + `"/>` +
			fmt.Sprintf(`<w:pgSz w:w="%d" w:h="%d"%s/><w:pgMar w:top="%d" w:right="%d" w:bottom="%d" w:left="%d" w:header="%d" w:footer="%d" w:gutter="0"/>`,
				twips(pageW), twips(pageH), orient, twips(15), twips(d.margin()), twips(15), twips(d.margin()), twips(8), twips(6)) +
			"</w:sectPr>"
	}
	body := &docxPart{w: w}
	body.section = func(f Frame) {
		body.b.WriteString(`<w:p><w:pPr><w:spacing w:before="0" w:after="0"/><w:rPr><w:sz w:val="2"/></w:rPr>` + sectPr() + `</w:pPr></w:p>`)
		addFrame(f)
	}
	addFrame(Frame{Header: d.Header, Footer: d.Footer})
	body.blocks(d.Body, contentW)

	document := xmlHead + "<w:document " + nsW + "><w:body>" + body.b.String() + sectPr() + "</w:body></w:document>"

	types := xmlHead + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`
	for _, ext := range []string{"png", "jpeg", "gif"} {
		if w.exts[ext] {
			types += `<Default Extension="` + ext + `" ContentType="image/` + ext + `"/>`
		}
	}
	parts := [][2]string{{"document", "document.main"}, {"styles", "styles"}}
	for i := range heads {
		parts = append(parts, [2]string{"header" + strconv.Itoa(i+1), "header"}, [2]string{"footer" + strconv.Itoa(i+1), "footer"})
	}
	for _, part := range parts {
		types += `<Override PartName="/word/` + part[0] + `.xml" ContentType="` + ctWord + part[1] + `+xml"/>`
	}
	types += `<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/></Types>`

	rels := func(inner string) string {
		return xmlHead + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + inner + "</Relationships>"
	}
	files := []struct {
		name, content string
	}{
		{"[Content_Types].xml", types},
		{"_rels/.rels", rels(`<Relationship Id="rId1" Type="` + relBase + `officeDocument" Target="word/document.xml"/>` +
			`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>`)},
		{"docProps/core.xml", xmlHead + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>` +
			esc(d.Title) + `</dc:title></cp:coreProperties>`},
		{"word/styles.xml", xmlHead + `<w:styles ` + nsW + `><w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:hAnsi="Calibri" w:cs="Calibri" w:eastAsia="Calibri"/>` +
			`<w:sz w:val="19"/></w:rPr></w:rPrDefault></w:docDefaults></w:styles>`},
		{"word/document.xml", document},
	}
	var frameRels strings.Builder
	for i := range heads {
		n, file := partNo(i), strconv.Itoa(i+1)
		frameRels.WriteString(`<Relationship Id="rHeader` + n + `" Type="` + relBase + `header" Target="header` + file + `.xml"/>` +
			`<Relationship Id="rFooter` + n + `" Type="` + relBase + `footer" Target="footer` + file + `.xml"/>`)
		add := func(name, content string) {
			files = append(files, struct{ name, content string }{name, content})
		}
		add("word/header"+file+".xml", xmlHead+"<w:hdr "+nsW+">"+heads[i].b.String()+"</w:hdr>")
		add("word/footer"+file+".xml", xmlHead+"<w:ftr "+nsW+">"+feet[i].b.String()+"</w:ftr>")
		add("word/_rels/header"+file+".xml.rels", rels(heads[i].rels.String()))
		add("word/_rels/footer"+file+".xml.rels", rels(feet[i].rels.String()))
	}
	files = append(files, struct{ name, content string }{"word/_rels/document.xml.rels", rels(`<Relationship Id="rStyles" Type="` + relBase + `styles" Target="styles.xml"/>` +
		frameRels.String() + body.rels.String())})
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	add := func(name string, data []byte) error {
		f, err := z.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	for _, f := range files {
		if err := add(f.name, []byte(f.content)); err != nil {
			return nil, err
		}
	}
	for i, m := range w.media {
		if err := add("word/media/"+w.names[i], m); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
