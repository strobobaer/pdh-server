// Package ttf prüft eine hochgeladene TrueType-Schrift und baut sie neu auf. Der Datei wird nichts geglaubt: Übernommen
// werden nur die zum Zeichnen nötigen Tabellen, alle Verweise sind geprüft, eingebettete Programme (Hinting), Bilder, SVG und
// alles Unbekannte fallen weg. Nur das Ergebnis darf gespeichert, an Browser gegeben und in PDF eingebettet werden.
package ttf

import (
	"encoding/binary"
	"errors"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf16"

	"golang.org/x/image/font/sfnt"
)

// MaxBytes: größte angenommene Datei.
const MaxBytes = 2 << 20

const (
	maxTables     = 64
	maxComponents = 256 // Teile einer zusammengesetzten Glyphe, über alle Ebenen gezählt
	maxDepth      = 5
	maxPoints     = 10_000    // Punkte einer Glyphe, auch einer zusammengesetzten; übliche haben unter 1 000
	maxAllPoints  = 3_000_000 // alle Glyphen zusammen (überlappende Einträge zählen jedes Mal)
	maxNames      = 4096      // Einträge der Namenstabelle
	maxNameBytes  = 16_000    // gelesener Teil eines Eintrags
)

// Meldungen für Anwender.
var (
	ErrSize     = errors.New("Die Schriftdatei ist leer oder größer als 2 MB.")
	ErrFormat   = errors.New("Das ist keine TrueType-Schrift (TTF). WOFF, OTF und Sammlungen (TTC) werden nicht angenommen.")
	ErrBroken   = errors.New("Die Schriftdatei ist beschädigt oder unvollständig.")
	ErrEmbed    = errors.New("Der Hersteller erlaubt das Einbetten dieser Schrift nicht.")
	ErrNoLatin  = errors.New("Die Schrift enthält keine deutschen Buchstaben.")
	ErrTooMuch  = errors.New("Die Schrift ist zu umfangreich aufgebaut.")
	ErrNameless = errors.New("Die Schrift trägt keinen Namen.")
)

// Font: das geprüfte Ergebnis.
type Font struct {
	Family, Style                  string
	Copyright, License, LicenseURL string
	Weight                         int
	Reserved                       bool // Der Urheber behält sich den Namen vor (OFL „Reserved Font Name“)
	Data                           []byte
}

type table map[string][]byte

func u16(b []byte, i int) int { return int(binary.BigEndian.Uint16(b[i:])) }
func u32(b []byte, i int) int { return int(binary.BigEndian.Uint32(b[i:])) }

// Rebuild prüft die Datei und liefert die neu aufgebaute Schrift.
func Rebuild(data []byte) (f *Font, err error) {
	if len(data) < 12 || len(data) > MaxBytes {
		return nil, ErrSize
	}
	defer func() { // letzter Riegel: ein übersehener Fall ist „beschädigt“, kein Absturz
		if recover() != nil {
			f, err = nil, ErrBroken
		}
	}()
	if v := u32(data, 0); v != 0x00010000 && v != 0x74727565 {
		return nil, ErrFormat
	}
	in, err := readTables(data)
	if err != nil {
		return nil, err
	}
	for name, size := range map[string]int{"head": 54, "hhea": 36, "maxp": 32, "OS/2": 78, "post": 32, "hmtx": 4, "loca": 4, "glyf": 1, "cmap": 4, "name": 6} {
		if len(in[name]) < size {
			if name == "glyf" || name == "loca" {
				return nil, ErrFormat
			}
			return nil, ErrBroken
		}
	}
	os2 := append([]byte(nil), in["OS/2"]...)
	switch v := u16(os2, 0); {
	case v == 0:
		os2 = os2[:78]
	case v == 1 && len(os2) >= 86:
		os2 = os2[:86]
	case v >= 2 && v <= 5 && len(os2) >= 96:
		os2 = os2[:96]
		if v == 5 { // Zusatzfelder der optischen Größe entfallen
			binary.BigEndian.PutUint16(os2, 4)
		}
	default:
		return nil, ErrBroken
	}
	// fsType: 2 = Einbetten verboten, 0x100 = keine Teilmengen (das PDF bettet nur benutzte Zeichen ein), 0x200 = nur Bilder
	if fs := u16(os2, 8); fs&0x000F == 2 || fs&0x0300 != 0 {
		return nil, ErrEmbed
	}

	head := append([]byte(nil), in["head"][:54]...)
	upem, locFmt := u16(head, 18), u16(head, 50)
	if u32(head, 12) != 0x5F0F3CF5 || upem < 16 || upem > 16384 || locFmt > 1 {
		return nil, ErrBroken
	}
	maxp := append([]byte(nil), in["maxp"][:32]...)
	n := u16(maxp, 4)
	hhea := append([]byte(nil), in["hhea"][:36]...)
	nm := u16(hhea, 34)
	if u32(maxp, 0) != 0x00010000 || n < 2 || nm < 1 || nm > n || len(in["hmtx"]) < nm*4+(n-nm)*2 {
		return nil, ErrBroken
	}
	glyf, loca, stats, err := rebuildGlyphs(in["glyf"], in["loca"], locFmt, n)
	if err != nil {
		return nil, err
	}
	binary.BigEndian.PutUint16(head[50:], 1)
	binary.BigEndian.PutUint16(head[52:], 0)
	binary.BigEndian.PutUint16(hhea[32:], 0)
	put := func(i, v int) { binary.BigEndian.PutUint16(maxp[i:], uint16(min(v, 0xFFFF))) }
	put(6, max(u16(maxp, 6), stats.points))
	put(8, max(u16(maxp, 8), stats.contours))
	put(10, max(u16(maxp, 10), stats.compPoints))
	put(12, max(u16(maxp, 12), stats.compContours))
	put(14, 2)
	for i := 16; i <= 26; i += 2 { // Angaben zu Hinting-Programmen
		put(i, 0)
	}
	put(28, max(u16(maxp, 28), stats.components))
	put(30, max(u16(maxp, 30), stats.depth))

	post := make([]byte, 32)
	copy(post[4:12], in["post"][4:12])
	binary.BigEndian.PutUint32(post, 0x00030000)

	names := readNames(in["name"])
	f = &Font{Family: names[1], Style: names[2], Copyright: names[0], License: names[13], LicenseURL: names[14], Weight: u16(os2, 4)}
	if names[16] != "" {
		f.Family, f.Style = names[16], names[17]
	}
	if f.Family = cut(f.Family, 80); f.Family == "" {
		return nil, ErrNameless
	}
	f.Reserved = strings.Contains(strings.ToLower(strings.Join(strings.Fields(names[0]), " ")), "reserved font name")
	f.Style, f.Copyright, f.License, f.LicenseURL = cut(f.Style, 40), cut(f.Copyright, 500), cut(f.License, 4000), cut(f.LicenseURL, 300)

	out := table{"head": head, "hhea": hhea, "maxp": maxp, "OS/2": os2, "post": post, "loca": loca, "glyf": glyf,
		"hmtx": append([]byte(nil), in["hmtx"][:nm*4+(n-nm)*2]...), "cmap": in["cmap"], "name": writeNames(f.fileNames())}
	// Zeichenzuordnung mit der Bibliothek lesen (geprüfter Leser) und schlicht neu schreiben
	mid, err := sfnt.Parse(assemble(out))
	if err != nil {
		return nil, ErrBroken
	}
	if out["cmap"], err = rebuildCmap(mid, n); err != nil {
		return nil, err
	}
	f.Data = assemble(out)
	if !Covers(f.Data, "ABCXYZabcxyz0123456789äöüÄÖÜß") {
		return nil, ErrNoLatin
	}
	return f, nil
}

// NeutralName steht in der Datei, wenn der Name der Schrift vorbehalten ist: Die neu aufgebaute Datei ist im Sinn der OFL eine
// geänderte Fassung und darf den Namen dann nicht tragen.
const NeutralName = "PDH Schrift"

func (f *Font) fileNames() *Font {
	if !f.Reserved {
		return f
	}
	c := *f
	c.Family = NeutralName
	return &c
}

// Covers: enthält die Schrift alle Zeichen?
func Covers(data []byte, chars string) bool {
	f, err := sfnt.Parse(data)
	if err != nil {
		return false
	}
	var buf sfnt.Buffer
	for _, r := range chars {
		if i, err := f.GlyphIndex(&buf, r); err != nil || i == 0 {
			return false
		}
	}
	return true
}

func readTables(b []byte) (table, error) {
	n := u16(b, 4)
	if n < 1 || n > maxTables || len(b) < 12+16*n {
		return nil, ErrBroken
	}
	out := table{}
	for i := 0; i < n; i++ {
		rec := b[12+16*i:]
		tag, off, size := string(rec[:4]), u32(rec, 8), u32(rec, 12)
		if off > len(b) || size > len(b)-off {
			return nil, ErrBroken
		}
		if _, dup := out[tag]; dup {
			return nil, ErrBroken
		}
		out[tag] = b[off : off+size]
	}
	return out, nil
}

type glyphStats struct{ points, contours, compPoints, compContours, components, depth int }

type glyphInfo struct {
	points, contours int
	parts            []int
	total, depth     int
	state            int // 0 offen, 1 in Arbeit, 2 fertig
}

func rebuildGlyphs(glyf, loca []byte, format, n int) (outGlyf, outLoca []byte, st glyphStats, err error) {
	width := 2 + 2*format
	if len(loca) < (n+1)*width {
		return nil, nil, st, ErrBroken
	}
	at := func(i int) int {
		if format == 0 {
			return u16(loca, i*2) * 2
		}
		return u32(loca, i*4)
	}
	infos := make([]glyphInfo, n)
	all := 0
	outLoca = make([]byte, 0, (n+1)*4)
	for i := 0; i < n; i++ {
		outLoca = binary.BigEndian.AppendUint32(outLoca, uint32(len(outGlyf)))
		from, to := at(i), at(i+1)
		if from > to || to > len(glyf) {
			return nil, nil, st, ErrBroken
		}
		if from == to {
			continue
		}
		g, info, gerr := rebuildGlyph(glyf[from:to], n)
		if gerr != nil {
			return nil, nil, st, gerr
		}
		if all += info.points; all > maxAllPoints {
			return nil, nil, st, ErrTooMuch
		}
		infos[i] = info
		outGlyf = append(outGlyf, g...)
		for len(outGlyf)%4 != 0 {
			outGlyf = append(outGlyf, 0)
		}
		if len(outGlyf) > 2*MaxBytes { // überlappende Einträge dürfen die Datei nicht aufblasen
			return nil, nil, st, ErrTooMuch
		}
	}
	outLoca = binary.BigEndian.AppendUint32(outLoca, uint32(len(outGlyf)))
	for i := range infos {
		if err := resolve(infos, i, 0); err != nil {
			return nil, nil, st, err
		}
		if g := infos[i]; len(g.parts) == 0 {
			st.points, st.contours = max(st.points, g.points), max(st.contours, g.contours)
		} else {
			st.compPoints, st.compContours = max(st.compPoints, g.points), max(st.compContours, g.contours)
			st.components, st.depth = max(st.components, len(g.parts)), max(st.depth, g.depth)
		}
	}
	return outGlyf, outLoca, st, nil
}

// resolve zählt zusammengesetzte Glyphen aus; Kreise, zu tiefe und zu breite Verschachtelung werden abgelehnt (der
// PDF-Teil löst sie sonst endlos auf).
func resolve(infos []glyphInfo, i, level int) error {
	g := &infos[i]
	if g.state == 2 {
		return nil
	}
	if g.state == 1 || level > maxDepth {
		return ErrTooMuch
	}
	g.state = 1
	for _, p := range g.parts {
		if err := resolve(infos, p, level+1); err != nil {
			return err
		}
		c := infos[p]
		g.points, g.contours = g.points+c.points, g.contours+c.contours
		g.total, g.depth = g.total+1+c.total, max(g.depth, c.depth+1)
		if g.total > maxComponents || g.depth > maxDepth || g.points > maxPoints {
			return ErrTooMuch
		}
	}
	g.state = 2
	return nil
}

// rebuildGlyph übernimmt Umriss oder Teileliste ohne Hinting-Programm.
func rebuildGlyph(b []byte, n int) ([]byte, glyphInfo, error) {
	var info glyphInfo
	if len(b) < 10 {
		return nil, info, ErrBroken
	}
	contours := int(int16(u16(b, 0)))
	out := append([]byte(nil), b[:10]...)
	if contours < 0 {
		binary.BigEndian.PutUint16(out, 0xFFFF)
		p := 10
		for more := true; more; {
			if p+4 > len(b) {
				return nil, info, ErrBroken
			}
			flags, part := u16(b, p), u16(b, p+2)
			size := 6
			if flags&0x0001 != 0 {
				size = 8
			}
			switch {
			case flags&0x0008 != 0:
				size += 2
			case flags&0x0040 != 0:
				size += 4
			case flags&0x0080 != 0:
				size += 8
			}
			if part >= n || p+size > len(b) || len(info.parts) >= maxComponents {
				return nil, info, ErrBroken
			}
			info.parts = append(info.parts, part)
			start := len(out)
			out = append(out, b[p:p+size]...)
			binary.BigEndian.PutUint16(out[start:], uint16(flags&^0x0100))
			p += size
			more = flags&0x0020 != 0
		}
		return out, info, nil
	}
	p := 10 + 2*contours
	if p+2 > len(b) {
		return nil, info, ErrBroken
	}
	points := 0
	for i := 0; i < contours; i++ {
		end := u16(b, 10+2*i)
		if end+1 <= points && !(i == 0 && end == 0) {
			return nil, info, ErrBroken
		}
		points = end + 1
	}
	if points > maxPoints {
		return nil, info, ErrTooMuch
	}
	out = append(out, b[10:p]...)
	out = append(out, 0, 0)
	p += 2 + u16(b, p)
	start := p
	coords := 0
	for seen := 0; seen < points; {
		if p >= len(b) {
			return nil, info, ErrBroken
		}
		fl := b[p]
		p++
		times := 1
		if fl&8 != 0 {
			if p >= len(b) {
				return nil, info, ErrBroken
			}
			times += int(b[p])
			p++
		}
		size := 0
		for _, m := range [2][2]byte{{2, 16}, {4, 32}} {
			if fl&m[0] != 0 {
				size++
			} else if fl&m[1] == 0 {
				size += 2
			}
		}
		if seen += times; seen > points {
			return nil, info, ErrBroken
		}
		coords += times * size
	}
	if p+coords > len(b) {
		return nil, info, ErrBroken
	}
	info.points, info.contours = points, contours
	return append(out, b[start:p+coords]...), info, nil
}

// rebuildCmap schreibt die Zuordnung der Grundebene (Unicode bis U+FFFF) als eine Tabelle im Format 4.
func rebuildCmap(f *sfnt.Font, n int) ([]byte, error) {
	type seg struct{ from, to, delta int }
	var segs []seg
	var buf sfnt.Buffer
	for r := 0x20; r < 0xFFFF; r++ {
		if r >= 0xD800 && r < 0xE000 {
			continue
		}
		gi, err := f.GlyphIndex(&buf, rune(r))
		g := int(gi)
		if err != nil || g == 0 || g >= n {
			continue
		}
		if k := len(segs) - 1; k >= 0 && segs[k].to == r-1 && segs[k].delta == g-r {
			segs[k].to = r
			continue
		}
		segs = append(segs, seg{r, r, g - r})
	}
	segs = append(segs, seg{0xFFFF, 0xFFFF, 1})
	size := 16 + 8*len(segs)
	if size > 0xFFFF {
		return nil, ErrTooMuch
	}
	log := int(math.Log2(float64(len(segs))))
	sr := 2 << log
	var b []byte
	w := func(vs ...int) {
		for _, v := range vs {
			b = binary.BigEndian.AppendUint16(b, uint16(v))
		}
	}
	w(0, 1, 3, 1, 0, 12, 4, size, 0, 2*len(segs), sr, log, 2*len(segs)-sr)
	for _, s := range segs {
		w(s.to)
	}
	w(0)
	for _, s := range segs {
		w(s.from)
	}
	for _, s := range segs {
		w(s.delta)
	}
	for range segs {
		w(0)
	}
	return b, nil
}

// readNames liest Name, Urheber und Lizenz (Kennungen 0, 1, 2, 13, 14, 16, 17), Englisch und Unicode zuerst.
func readNames(b []byte) map[int]string {
	out, rank := map[int]string{}, map[int]int{}
	n, base := u16(b, 2), u16(b, 4)
	for i := 0; i < min(n, maxNames) && 6+12*(i+1) <= len(b); i++ {
		r := b[6+12*i:]
		pid, eid, lang, id, size, off := u16(r, 0), u16(r, 2), u16(r, 4), u16(r, 6), u16(r, 8), base+u16(r, 10)
		if off+size > len(b) || !(id <= 2 || id == 13 || id == 14 || id == 16 || id == 17) {
			continue
		}
		wide, q := pid == 3 && (eid == 1 || eid == 10) || pid == 0, 0
		switch {
		case wide && lang == 0x409:
			q = 3
		case wide:
			q = 2
		case pid == 1 && eid == 0:
			q = 1
		}
		if q <= rank[id] || size == 0 { // Rang vor dem Lesen: höchstens dreimal je Kennung, egal wie viele Einträge
			continue
		}
		raw, s := b[off:off+min(size, maxNameBytes)], ""
		if wide {
			u := make([]uint16, len(raw)/2)
			for k := range u {
				u[k] = uint16(u16(raw, 2*k))
			}
			s = string(utf16.Decode(u))
		} else {
			rs := make([]rune, len(raw))
			for k, c := range raw {
				if rs[k] = rune(c); c == 0xA9 {
					rs[k] = '©'
				} else if c >= 0x80 {
					rs[k] = '?'
				}
			}
			s = string(rs)
		}
		if s != "" {
			out[id], rank[id] = s, q
		}
	}
	return out
}

// cut entfernt Steuerzeichen und kürzt.
func cut(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' {
			return ' '
		}
		if unicode.IsControl(r) || r == unicode.ReplacementChar || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		s = strings.TrimSpace(string(r[:n]))
	}
	return s
}

func writeNames(f *Font) []byte {
	full := strings.TrimSpace(f.Family + " " + f.Style)
	recs := []struct {
		id int
		v  string
	}{{0, f.Copyright}, {1, f.Family}, {2, f.Style}, {4, full}, {6, strings.ReplaceAll(full, " ", "-")}, {13, f.License}, {14, f.LicenseURL}}
	var dir, data []byte
	n := 0
	for _, r := range recs {
		if r.v == "" {
			continue
		}
		start := len(data)
		for _, u := range utf16.Encode([]rune(r.v)) {
			data = binary.BigEndian.AppendUint16(data, u)
		}
		for _, v := range []int{3, 1, 0x409, r.id, len(data) - start, start} {
			dir = binary.BigEndian.AppendUint16(dir, uint16(v))
		}
		n++
	}
	out := binary.BigEndian.AppendUint16(nil, 0)
	out = binary.BigEndian.AppendUint16(out, uint16(n))
	out = binary.BigEndian.AppendUint16(out, uint16(6+12*n))
	return append(append(out, dir...), data...)
}

func checksum(b []byte) uint32 {
	var s uint32
	for i := 0; i < len(b); i += 4 {
		var w [4]byte
		copy(w[:], b[i:])
		s += binary.BigEndian.Uint32(w[:])
	}
	return s
}

func assemble(t table) []byte {
	tags := make([]string, 0, len(t))
	for k := range t {
		tags = append(tags, k)
	}
	sort.Strings(tags)
	n := len(tags)
	log := int(math.Log2(float64(n)))
	out := binary.BigEndian.AppendUint32(nil, 0x00010000)
	for _, v := range []int{n, 16 << log, log, 16*n - 16<<log} {
		out = binary.BigEndian.AppendUint16(out, uint16(v))
	}
	off, headAt := 12+16*n, 0
	var body []byte
	for _, k := range tags {
		d := append([]byte(nil), t[k]...)
		if k == "head" {
			headAt = off
			binary.BigEndian.PutUint32(d[8:], 0)
		}
		out = append(out, k...)
		for _, v := range []uint32{checksum(d), uint32(off), uint32(len(d))} {
			out = binary.BigEndian.AppendUint32(out, v)
		}
		for len(d)%4 != 0 {
			d = append(d, 0)
		}
		body = append(body, d...)
		off += len(d)
	}
	out = append(out, body...)
	binary.BigEndian.PutUint32(out[headAt+8:], 0xB1B0AFBA-checksum(out))
	return out
}
