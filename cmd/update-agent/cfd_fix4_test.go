package main

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// I1: eine Schwärzung für alle Schreibweisen (Anführungszeichen mit Leerzeichen, \f, \"…\").
func TestCfdRedactKeyForms(t *testing.T) {
	for _, c := range []struct {
		in         string
		gone, keep []string
	}{
		{`TUNNEL_TOKEN="abc geheim123"`, []string{"abc", "geheim123"}, []string{"TUNNEL_TOKEN"}},
		{`token: 'x y' ok`, []string{"x", "y'"}, []string{"ok", "token"}},
		{"run --token\fabc --a", []string{"abc"}, []string{"--a"}},
		{"run --token\vabc", []string{"abc"}, nil},
		{`run --token \"ab cd\" --a`, []string{"ab", "cd"}, []string{"--a"}},
		{`{"token":"ab cd","x":1}`, []string{"ab", "cd"}, []string{`"x":1`}},
		{`TUNNEL_TOKEN: "p q r"`, []string{"p q", " r"}, nil},
		{"Token = 'a b'\nnext line", []string{"a b"}, []string{"next line"}},
		{`TOKEN="offen geheim123`, []string{"geheim123", "offen"}, nil},
		{`tokens are fine, mytoken: keep`, []string{"keep"}, []string{"tokens are fine"}},
	} {
		got := cfdRedact(c.in)
		for _, g := range c.gone {
			if strings.Contains(got, g) {
				t.Errorf("%q -> %q enthält noch %q", c.in, got, g)
			}
		}
		for _, k := range c.keep {
			if !strings.Contains(got, k) {
				t.Errorf("%q -> %q verliert %q", c.in, got, k)
			}
		}
	}
}

const cfdShowKey = "systemctl show -p LoadState -p ActiveState -p UnitFileState -p MainPID -p NRestarts cloudflared"

// I2: Die Wartefrist gilt für alles zusammen – auch für eine Abfrage, die hängt, und für einen Zustand, der erst
// nach Ablauf der Frist geliefert wird.
func TestCfdEnsureRunningDeadline(t *testing.T) {
	old := cfdEnsureWait
	cfdEnsureWait = 150 * time.Millisecond
	t.Cleanup(func() { cfdEnsureWait = old })
	const active = "LoadState=loaded\nActiveState=active\nUnitFileState=enabled\nMainPID=812\nNRestarts=0\n"
	t.Run("Abfrage hängt bis zum Ende der Frist", func(t *testing.T) {
		s := newCfdSc(t)
		s.a.cfdCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "systemctl" && len(args) > 0 && args[0] == "show" {
				select { // eigene Höchstzeit: ohne wirksame Frist endet die Abfrage nach 2 s und der Test wird rot
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(2 * time.Second):
					return nil, errors.New("Abfrage hing bis zur Höchstzeit")
				}
			}
			return nil, nil
		}
		begin := time.Now()
		if s.a.cfdEnsureRunning(t.Context(), &cfdJob{WasRunning: true}) {
			t.Error("hängende Abfrage gilt als aktiv")
		}
		if d := time.Since(begin); d > time.Second {
			t.Errorf("Frist nicht wirksam: %v", d)
		}
	})
	t.Run("Zustand kommt nach der Frist", func(t *testing.T) {
		s := newCfdSc(t)
		s.a.cfdCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "systemctl" && len(args) > 0 && args[0] == "show" {
				time.Sleep(400 * time.Millisecond) // ignoriert ctx und liefert zu spät „aktiv“
				return []byte(active), nil
			}
			return nil, nil
		}
		if s.a.cfdEnsureRunning(t.Context(), &cfdJob{WasRunning: true}) {
			t.Error("ein nach der Frist gelieferter Zustand zählt")
		}
	})
	t.Run("erster Lesefehler startet den Dienst", func(t *testing.T) {
		s := newCfdSc(t)
		var started atomic.Bool
		var reads atomic.Int32
		s.a.cfdCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			if name == "systemctl" && len(args) > 0 && args[0] == "start" {
				started.Store(true)
				return nil, nil
			}
			if name == "systemctl" && len(args) > 0 && args[0] == "show" {
				if reads.Add(1) == 1 {
					return nil, errors.New("exit status 1")
				}
				if started.Load() {
					return []byte(active), nil
				}
				return []byte("LoadState=loaded\nActiveState=inactive\nMainPID=0\nNRestarts=0\n"), nil
			}
			return nil, nil
		}
		if !s.a.cfdEnsureRunning(t.Context(), &cfdJob{WasRunning: true}) || !started.Load() {
			t.Errorf("Start nicht aufgerufen oder nicht aktiv (gestartet: %v)", started.Load())
		}
	})
}
