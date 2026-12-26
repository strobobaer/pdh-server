package sysload

import "time"

// Sample: eine Messung. Zeiger bzw. leere Listen = nicht verfügbar. Die kurzen JSON-Namen
// halten das Lebenszeichen im Verbund klein.
type Sample struct {
	At        time.Time `json:"at"`
	Host      string    `json:"host,omitempty"`
	Cores     int       `json:"cores,omitempty"`
	CPU       *float64  `json:"cpu,omitempty"`    // Prozent aller Kerne
	IOWait    *float64  `json:"iowait,omitempty"` // Prozent Warten auf Festplatten
	Load1     *float64  `json:"l1,omitempty"`
	Load5     *float64  `json:"l5,omitempty"`
	Load15    *float64  `json:"l15,omitempty"`
	MemTotal  *uint64   `json:"mt,omitempty"` // Bytes
	MemAvail  *uint64   `json:"ma,omitempty"` // MemAvailable, nicht „frei“
	SwapTotal *uint64   `json:"st,omitempty"`
	SwapFree  *uint64   `json:"sf,omitempty"`
	Uptime    *float64  `json:"up,omitempty"`   // Sekunden seit Neustart
	Temp      *float64  `json:"temp,omitempty"` // °C
	Disks     []Disk    `json:"disks,omitempty"`
	MoreDisks bool      `json:"md,omitempty"`  // es gibt mehr Laufwerke als gezeigt
	Age       float64   `json:"age,omitempty"` // nur im Lebenszeichen: Sekunden seit der Messung
	Nets      []Net     `json:"nets,omitempty"`
	Services  []Service `json:"svc,omitempty"`
}

// Disk: ein Dateisystem. Total = 0: nicht lesbar (Stalled: antwortet nicht).
type Disk struct {
	Mount   string   `json:"m"`
	Device  string   `json:"d,omitempty"`
	FSType  string   `json:"fs,omitempty"`
	Total   uint64   `json:"t,omitempty"`
	Used    uint64   `json:"u,omitempty"`
	Avail   uint64   `json:"a,omitempty"`
	Read    *float64 `json:"r,omitempty"` // Bytes je Sekunde
	Write   *float64 `json:"w,omitempty"`
	Stalled bool     `json:"x,omitempty"`
}

// Net: eine Netzwerkschnittstelle, Bytes je Sekunde.
type Net struct {
	Name string   `json:"n"`
	Rx   *float64 `json:"rx,omitempty"`
	Tx   *float64 `json:"tx,omitempty"`
}

// Service: Verbrauch eines Dienstes bzw. Containers aus seiner cgroup.
type Service struct {
	Name      string   `json:"n"`
	CPU       *float64 `json:"cpu,omitempty"` // Prozent aller Kerne
	Mem       *uint64  `json:"mem,omitempty"` // Bytes ohne Dateizwischenspeicher
	Container string   `json:"c,omitempty"`   // Kennung (12 Zeichen); Name kommt vom Update-Agent
}

func pct(part, total uint64) *float64 {
	if total == 0 {
		return nil
	}
	v := float64(part) / float64(total) * 100
	return &v
}

// MemUsedPct: belegt = gesamt minus verfügbar.
func (s Sample) MemUsedPct() *float64 {
	if s.MemTotal == nil || s.MemAvail == nil || *s.MemAvail > *s.MemTotal {
		return nil
	}
	return pct(*s.MemTotal-*s.MemAvail, *s.MemTotal)
}

// SwapUsedPct: ohne Swap nicht verfügbar.
func (s Sample) SwapUsedPct() *float64 {
	if s.SwapTotal == nil || s.SwapFree == nil || *s.SwapFree > *s.SwapTotal {
		return nil
	}
	return pct(*s.SwapTotal-*s.SwapFree, *s.SwapTotal)
}

// UsedPct wie df: belegt im Verhältnis zu dem, was Dienste nutzen können.
func (d Disk) UsedPct() *float64 {
	if d.Total == 0 {
		return nil
	}
	return pct(d.Used, d.Used+d.Avail)
}

// Metric: ein Wert für die Ablage. Key = Name oder Name:Gegenstand („disk.pct:/“).
type Metric struct {
	Key   string
	Value float64
}

// Metrics: alle vorhandenen Werte; fehlende fehlen auch hier.
func (s Sample) Metrics() []Metric {
	var m []Metric
	f := func(k string, v *float64) {
		if v != nil {
			m = append(m, Metric{k, *v})
		}
	}
	u := func(k string, v *uint64) {
		if v != nil {
			m = append(m, Metric{k, float64(*v)})
		}
	}
	f("cpu", s.CPU)
	f("iowait", s.IOWait)
	f("load1", s.Load1)
	f("mem.pct", s.MemUsedPct())
	f("swap.pct", s.SwapUsedPct())
	f("temp", s.Temp)
	f("uptime", s.Uptime)
	for _, d := range s.Disks {
		f("disk.pct:"+d.Mount, d.UsedPct())
		if d.Total > 0 {
			m = append(m, Metric{"disk.used:" + d.Mount, float64(d.Used)})
		}
		f("disk.read:"+d.Mount, d.Read)
		f("disk.write:"+d.Mount, d.Write)
	}
	for _, n := range s.Nets {
		f("net.rx:"+n.Name, n.Rx)
		f("net.tx:"+n.Name, n.Tx)
	}
	for _, v := range s.Services {
		name := v.Name
		if v.Container != "" { // Container und Dienst dürfen gleich heißen
			name = "container:" + name
		}
		f("svc.cpu:"+name, v.CPU)
		u("svc.mem:"+name, v.Mem)
	}
	return m
}
