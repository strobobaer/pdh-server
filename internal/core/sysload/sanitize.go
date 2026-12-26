package sysload

import (
	"math"
	"slices"
	"strings"
)

// Längen in Byte: Namen und Pfade stehen im Lebenszeichen und als Schlüssel in der Datenbank.
const (
	maxName   = 80
	maxDevice = 100
	maxMount  = 160
)

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// Clip: Kopie mit gekürzten Namen und Pfaden. Die Vorlage bleibt unverändert.
func (s Sample) Clip() Sample {
	s.Host = clip(s.Host, maxName)
	s.Disks, s.Nets, s.Services = slices.Clone(s.Disks), slices.Clone(s.Nets), slices.Clone(s.Services)
	for i := range s.Disks {
		d := &s.Disks[i]
		d.Mount, d.Device, d.FSType = clip(d.Mount, maxMount), clip(d.Device, maxDevice), clip(d.FSType, maxName)
	}
	for i := range s.Nets {
		s.Nets[i].Name = clip(s.Nets[i].Name, maxName)
	}
	for i := range s.Services {
		v := &s.Services[i]
		v.Name, v.Container = clip(v.Name, maxName), clip(v.Container, maxName)
	}
	return s
}

// within: v nur, wenn endlich und im Bereich.
func within(v *float64, lo, hi float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < lo || *v > hi {
		return nil
	}
	return v
}

// Sanitize: für Werte eines anderen Servers – gekürzt, in der Anzahl begrenzt, Unsinniges
// ist „nicht verfügbar“.
func (s Sample) Sanitize() Sample {
	s = s.Clip()
	if len(s.Disks) > maxDisks {
		s.Disks, s.MoreDisks = s.Disks[:maxDisks], true
	}
	s.Nets = s.Nets[:min(len(s.Nets), maxNets)]
	s.Services = s.Services[:min(len(s.Services), maxServices)]
	if s.Cores < 0 || s.Cores > 4096 {
		s.Cores = 0
	}
	const huge = math.MaxFloat64
	s.CPU, s.IOWait = within(s.CPU, 0, 100), within(s.IOWait, 0, 100)
	s.Load1, s.Load5, s.Load15 = within(s.Load1, 0, huge), within(s.Load5, 0, huge), within(s.Load15, 0, huge)
	s.Uptime, s.Temp = within(s.Uptime, 0, huge), within(s.Temp, 0, 150)
	if s.MemTotal != nil && s.MemAvail != nil && *s.MemAvail > *s.MemTotal {
		s.MemAvail = nil
	}
	if s.SwapTotal != nil && s.SwapFree != nil && *s.SwapFree > *s.SwapTotal {
		s.SwapFree = nil
	}
	for i := range s.Disks {
		d := &s.Disks[i]
		if d.Used > d.Total || d.Avail > d.Total {
			d.Total, d.Used, d.Avail = 0, 0, 0
		}
		d.Read, d.Write = within(d.Read, 0, huge), within(d.Write, 0, huge)
	}
	for i := range s.Nets {
		n := &s.Nets[i]
		n.Rx, n.Tx = within(n.Rx, 0, huge), within(n.Tx, 0, huge)
	}
	for i := range s.Services {
		s.Services[i].CPU = within(s.Services[i].CPU, 0, 100)
	}
	return s
}
