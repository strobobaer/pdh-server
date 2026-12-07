package main

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// cfdFake: Attrappe für die Nähte cfdCmd und cfdUnit (kein echtes systemd, dpkg oder Linux nötig).
// Schlüssel: name + " " + args… bzw. "unit " + argv….
type cfdFake struct {
	mu      sync.Mutex
	out     map[string]string
	err     map[string]error
	calls   []string
	on      map[string]func()
	status  string // Paketstatus („Want ok State“), Vorgabe „install ok installed“
	version string // Version aus „dpkg-query“
}

func newCfdFake() *cfdFake {
	return &cfdFake{out: map[string]string{}, err: map[string]error{}, on: map[string]func(){}, status: "install ok installed"}
}

func (f *cfdFake) answer(key string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, key)
	hook := f.on[key]
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if e, ok := f.err[key]; ok {
		return []byte(f.out[key]), e
	}
	if o, ok := f.out[key]; ok {
		return []byte(o), nil
	}
	return nil, errors.New("unbekannter Aufruf: " + key)
}

func (f *cfdFake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if name == "dpkg-query" {
		f.mu.Lock()
		_, has := f.out[key]
		_, hasErr := f.err[key]
		st, ver := f.status, f.version
		f.mu.Unlock()
		if !has && !hasErr {
			f.mu.Lock()
			f.calls = append(f.calls, key)
			f.mu.Unlock()
			return []byte(st + "\t" + ver), nil
		}
	}
	return f.answer(key)
}

func (f *cfdFake) unit(_ context.Context, c unitCall) ([]byte, error) {
	key := "unit " + strings.Join(c.Argv, " ")
	f.mu.Lock()
	n := len(c.Argv)
	switch {
	case strings.Contains(key, "apt-mark hold"):
		f.status = "hold ok installed"
	case strings.Contains(key, "apt-mark unhold"):
		f.status = "install ok installed"
	case n >= 7 && c.Argv[0] == "/bin/sh": // Skript: Datei, Parameter 2 (= 1: Festhalten vorher lösen), Parameter 3 (= 1: danach festhalten)
		if c.Argv[n-2] == "1" {
			f.status = "install ok installed"
		}
		if c.Argv[n-1] == "1" {
			f.status = "hold ok installed"
		}
	}
	f.mu.Unlock()
	return f.answer(key)
}
