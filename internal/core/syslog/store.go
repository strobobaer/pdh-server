package syslog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Ablage der Geräte-Meldungen: Tagesdateien syslog-JJJJ-MM-TT-NNN.jsonl (in Abschnitten, damit die Gesamtgröße
// genau begrenzt werden kann), 30 Tage und höchstens 2 GB. Geschrieben wird in einem eigenen Lauf über eine
// begrenzte Warteschlange: Eine volle oder kaputte Platte hält nie den Empfang oder das PDH an – dann gehen
// Meldungen verloren und werden gezählt. Dateinamen entstehen nur aus dem Datum, nie aus Eingaben.

// Record: eine gespeicherte Meldung. Zeit ist die Empfangszeit am Server.
type Record struct {
	Time       time.Time `json:"t"`
	Assets     []string  `json:"a"`
	Sender     string    `json:"ip"`
	Level      string    `json:"l"`
	Host       string    `json:"h,omitempty"`
	App        string    `json:"p,omitempty"`
	Msg        string    `json:"m"`
	DeviceTime string    `json:"d,omitempty"`
}

// StoreOptions: Nullwerte = 30 Tage, 2 GB, Abschnitte zu 32 MB, 4096 wartende Meldungen.
type StoreOptions struct {
	Days         int
	MaxBytes     int64
	SegmentBytes int64
	Queue        int
	PruneEvery   time.Duration      // Vorgabe 1 h
	Remove       func(string) error // Vorgabe os.Remove (für Tests)
}

type Store struct {
	dir   string
	opt   StoreOptions
	in    chan Record
	flush chan chan struct{}
	stop  chan struct{}
	done  chan struct{}
	once  sync.Once
	lost  atomic.Int64
	// full: Platz lässt sich nicht freimachen – es wird nicht gespeichert
	full atomic.Bool

	// nur im Schreib-Lauf
	file    *os.File
	w       *bufio.Writer
	name    string
	day     string
	size    int64
	pending int64
	retryAt time.Time
}

var segmentRe = regexp.MustCompile(`^syslog-(\d{4}-\d{2}-\d{2})-(\d{3,6})\.jsonl$`)

var berlin = func() *time.Location {
	if l, err := time.LoadLocation("Europe/Berlin"); err == nil {
		return l
	}
	return time.Local
}()

func dayOf(t time.Time) string { return t.In(berlin).Format("2006-01-02") }

func NewStore(dir string, opt StoreOptions) *Store {
	if opt.Days <= 0 {
		opt.Days = 30
	}
	if opt.MaxBytes <= 0 {
		opt.MaxBytes = 2 << 30
	}
	if opt.SegmentBytes <= 0 {
		opt.SegmentBytes = 32 << 20
	}
	if opt.Queue <= 0 {
		opt.Queue = 4096
	}
	if opt.PruneEvery <= 0 {
		opt.PruneEvery = time.Hour
	}
	if opt.Remove == nil {
		opt.Remove = os.Remove
	}
	s := &Store{dir: dir, opt: opt, in: make(chan Record, opt.Queue), flush: make(chan chan struct{}),
		stop: make(chan struct{}), done: make(chan struct{})}
	go s.run()
	return s
}

func (s *Store) Dir() string { return s.dir }

// Lost: seit dem Start verworfene Meldungen (Warteschlange voll oder Schreiben fehlgeschlagen).
func (s *Store) Lost() int64 { return s.lost.Load() }

// Add nimmt eine Meldung an, ohne je zu warten.
func (s *Store) Add(r Record) {
	select {
	case <-s.stop:
		s.lost.Add(1)
		return
	default:
	}
	select {
	case s.in <- r:
	default:
		s.lost.Add(1)
	}
}

// Problem: warum gerade nicht gespeichert wird ("" = alles gut).
func (s *Store) Problem() string {
	if s.full.Load() {
		return "Alte Meldungsdateien lassen sich nicht löschen. Neue Meldungen werden nicht gespeichert (Rechte im Ordner „geraete“ prüfen)."
	}
	return ""
}

// Flush schreibt das beim Aufruf Wartende auf die Platte; endet auch mit ctx.
func (s *Store) Flush(ctx context.Context) {
	ack := make(chan struct{})
	select {
	case s.flush <- ack:
	case <-s.done:
		return
	case <-ctx.Done():
		return
	}
	select {
	case <-ack:
	case <-ctx.Done():
	}
}

// Close schreibt den Rest und beendet den Schreib-Lauf.
func (s *Store) Close() {
	s.once.Do(func() { close(s.stop) })
	<-s.done
}

func (s *Store) run() {
	defer close(s.done)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	prune := time.NewTicker(s.opt.PruneEvery)
	defer prune.Stop()
	s.prune(s.name)
	// nur, was beim Aufruf schon wartet: unter Dauerlast endete das sonst nie
	drain := func() {
		for range len(s.in) {
			s.write(<-s.in)
		}
		s.sync()
	}
	for {
		select {
		case r := <-s.in:
			s.write(r)
		case <-tick.C:
			s.sync()
		case <-prune.C:
			s.prune(s.name)
		case ack := <-s.flush:
			drain()
			close(ack)
		case <-s.stop:
			drain()
			s.closeFile()
			return
		}
	}
}

// fail: Datei schließen, Ungeschriebenes zählen, kurz warten.
func (s *Store) fail() {
	s.lost.Add(s.pending)
	s.pending = 0
	if s.file != nil {
		s.file.Close()
	}
	s.file, s.w, s.name = nil, nil, ""
	s.retryAt = time.Now().Add(5 * time.Second)
}

func (s *Store) sync() {
	if s.w == nil || s.pending == 0 {
		return
	}
	if err := s.w.Flush(); err != nil {
		s.fail()
		return
	}
	s.pending = 0
}

func (s *Store) closeFile() {
	s.sync()
	if s.file != nil {
		s.file.Close()
	}
	s.file, s.w, s.name = nil, nil, ""
}

func (s *Store) write(r Record) {
	line, err := json.Marshal(r)
	if err != nil {
		s.lost.Add(1)
		return
	}
	line = append(line, '\n')
	day := dayOf(r.Time)
	if day < s.day {
		day = s.day // kurz vor Mitternacht empfangen, danach geschrieben
	}
	if s.file == nil || day != s.day || s.size+int64(len(line)) > s.opt.SegmentBytes {
		if time.Now().Before(s.retryAt) || !s.open(day, int64(len(line))) {
			s.lost.Add(1)
			return
		}
	}
	s.pending++
	if _, err := s.w.Write(line); err != nil {
		s.fail()
		return
	}
	s.size += int64(len(line))
}

// open: den letzten Abschnitt des Tages weiterschreiben, sonst den nächsten anlegen; dann aufräumen.
func (s *Store) open(day string, need int64) bool {
	s.closeFile()
	if err := os.MkdirAll(s.dir, 0o750); err != nil {
		s.fail()
		return false
	}
	idx, size := 1, int64(0)
	for _, f := range s.segments() {
		if f.day == day {
			idx, size = f.idx, f.size
		}
	}
	if size > 0 && size+need > s.opt.SegmentBytes {
		idx, size = idx+1, 0
	}
	name := fmt.Sprintf("syslog-%s-%03d.jsonl", day, idx)
	// erst Platz schaffen; geht das nicht, wird nichts über die Grenze hinaus geschrieben
	ok := s.prune(name)
	s.full.Store(!ok)
	if !ok {
		s.retryAt = time.Now().Add(5 * time.Second)
		return false
	}
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640)
	if err != nil {
		s.fail()
		return false
	}
	s.file, s.w, s.name, s.day, s.size = f, bufio.NewWriterSize(f, 64<<10), name, day, size
	return true
}

type segment struct {
	name, day string
	idx       int
	size      int64
}

// segments: eigene Dateien, älteste zuerst.
func (s *Store) segments() []segment {
	entries, _ := os.ReadDir(s.dir)
	var out []segment
	for _, e := range entries {
		m := segmentRe.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		idx, _ := strconv.Atoi(m[2])
		out = append(out, segment{e.Name(), m[1], idx, info.Size()})
	}
	slices.SortFunc(out, func(a, b segment) int {
		if c := strings.Compare(a.day, b.day); c != 0 {
			return c
		}
		return a.idx - b.idx
	})
	return out
}

// prune: alles älter als Days Tage weg (auch die offene Datei); dann die ältesten, bis samt dem Abschnitt
// current MaxBytes reichen. false: es ließ sich nicht genug Platz schaffen.
func (s *Store) prune(current string) bool {
	limit := dayOf(time.Now().AddDate(0, 0, -s.opt.Days))
	var total int64
	var keep []segment
	for _, f := range s.segments() {
		if f.day < limit && f.name != current || f.day < limit && f.name == s.name {
			if f.name == s.name {
				s.closeFile()
			}
			if s.opt.Remove(filepath.Join(s.dir, f.name)) == nil {
				continue
			}
		}
		if f.name != current {
			total += f.size
			keep = append(keep, f)
		}
	}
	for _, f := range keep {
		if total <= s.opt.MaxBytes-s.opt.SegmentBytes {
			break
		}
		if s.opt.Remove(filepath.Join(s.dir, f.name)) == nil {
			total -= f.size
		}
	}
	return total <= s.opt.MaxBytes-s.opt.SegmentBytes
}

// Size: belegter Platz aller Dateien.
func (s *Store) Size() int64 {
	var n int64
	for _, f := range s.segments() {
		n += f.size
	}
	return n
}

// Filter: Nullwerte schränken nicht ein. Asset: nur Meldungen dieses IT-Assets. Allow: Sicht anhand der
// IT-Assets einer Meldung. Match: weitere Bedingung.
type Filter struct {
	From, To time.Time
	MinLevel string
	Text     string
	Asset    string
	Allow    func(assets []string) bool
	Match    func(Record) bool
	Limit    int   // 0 = alle
	MaxScan  int64 // höchstens so viele Bytes lesen (Vorgabe 512 MB)
}

var rank = map[string]int{"debug": 1, "info": 2, "warn": 3, "error": 4}

func (f *Filter) match(r Record) bool {
	if !f.From.IsZero() && r.Time.Before(f.From) || !f.To.IsZero() && r.Time.After(f.To) || rank[r.Level] < rank[f.MinLevel] {
		return false
	}
	if f.Asset != "" && !slices.Contains(r.Assets, f.Asset) || f.Allow != nil && !f.Allow(r.Assets) {
		return false
	}
	if f.Text != "" && !strings.Contains(strings.ToLower(r.Host+" "+r.App+" "+r.Msg), strings.ToLower(f.Text)) {
		return false
	}
	return f.Match == nil || f.Match(r)
}

// Query liefert die passenden Meldungen, neueste zuerst. more: es gibt (vermutlich) weitere.
func (s *Store) Query(ctx context.Context, f Filter) (out []Record, more bool) {
	s.Flush(ctx)
	if f.MaxScan <= 0 {
		f.MaxScan = 512 << 20
	}
	segs := s.segments()
	var scanned int64
	for i := len(segs) - 1; i >= 0; i-- {
		seg := segs[i]
		if !f.From.IsZero() && seg.day < dayOf(f.From) {
			break
		}
		if !f.To.IsZero() && seg.day > dayOf(f.To.Add(24*time.Hour)) {
			continue
		}
		if f.Limit > 0 && len(out) >= f.Limit || scanned >= f.MaxScan || ctx.Err() != nil {
			return out, true
		}
		var found []Record
		scanned += s.scan(ctx, seg.name, f.Asset, func(r Record) {
			if !f.match(r) {
				return
			}
			found = append(found, r)
			if f.Limit > 0 && len(found) >= 2*f.Limit {
				found, more = slices.Delete(found, 0, len(found)-f.Limit), true
			}
		})
		slices.Reverse(found)
		out = append(out, found...)
		if f.Limit > 0 && len(out) > f.Limit {
			out, more = out[:f.Limit], true
		}
	}
	return out, more || ctx.Err() != nil
}

// scan liest einen Abschnitt; asset filtert vor dem Zerlegen.
func (s *Store) scan(ctx context.Context, name, asset string, fn func(Record)) (n int64) {
	file, err := os.Open(filepath.Join(s.dir, name))
	if err != nil {
		return 0
	}
	defer file.Close()
	br := bufio.NewReaderSize(file, 64<<10)
	want := []byte(asset)
	for i := 0; ; i++ {
		line, err := br.ReadBytes('\n')
		n += int64(len(line))
		if err == nil && bytes.Contains(line, want) {
			var r Record
			if json.Unmarshal(line, &r) == nil {
				fn(r)
			}
		}
		if err != nil || i%4096 == 0 && ctx.Err() != nil {
			return n
		}
	}
}
