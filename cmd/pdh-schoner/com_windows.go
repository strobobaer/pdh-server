//go:build windows

package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Eigene COM-Aufrufe für WebView2: Schnittstellenzeiger mit Methodennummern (Liste und Prüfung in
// testdata/webview2-methoden.txt bzw. TestWebView2MethodSlots) und Ereignisobjekte ohne Panik-Weg.

// mustGUID liest eine feste Kennung; eine unlesbare ergibt die Null-Kennung (jede Abfrage damit scheitert sauber).
func mustGUID(s string) windows.GUID {
	g, _ := windows.GUIDFromString(s)
	return g
}

// comObj ist ein COM-Schnittstellenzeiger: das erste Wort zeigt auf die Methodentabelle.
type comObj struct{ vtbl *[256]uintptr }

// call ruft die Methode mit der Nummer slot.
//
//go:uintptrescapes
func (o *comObj) call(slot int, args ...uintptr) uintptr {
	a := make([]uintptr, 0, len(args)+1)
	a = append(a, uintptr(unsafe.Pointer(o)))
	a = append(a, args...)
	r, _, _ := syscall.SyscallN(o.vtbl[slot], a...)
	return r
}

func (o *comObj) addRef() {
	if o != nil {
		o.call(1)
	}
}

func (o *comObj) release() {
	if o != nil {
		o.call(2)
	}
}

// query fragt eine weitere Schnittstelle ab (nil, wenn das Objekt sie nicht hat).
func (o *comObj) query(iid *windows.GUID) *comObj {
	var out *comObj
	if o == nil || hresult(o.call(0, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))) != nil {
		return nil
	}
	return out
}

// hresult: negative Werte sind Fehler.
func hresult(r uintptr) error {
	if int32(uint32(r)) < 0 {
		return fmt.Errorf("HRESULT 0x%08X", uint32(r))
	}
	return nil
}

func boolArg(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// getString liest eine Text-Eigenschaft (LPWSTR, vom Aufgerufenen angelegt) und gibt den Speicher frei.
func (o *comObj) getString(slot int) (string, error) {
	var p *uint16
	if err := hresult(o.call(slot, uintptr(unsafe.Pointer(&p)))); err != nil {
		return "", err
	}
	if p == nil {
		return "", nil
	}
	s := windows.UTF16PtrToString(p)
	windows.CoTaskMemFree(unsafe.Pointer(p))
	return s, nil
}

func (o *comObj) getInt(slot int) (int32, error) {
	var v int32
	err := hresult(o.call(slot, uintptr(unsafe.Pointer(&v))))
	return v, err
}

// putBool setzt eine BOOL-Eigenschaft (als Wert, nicht als Zeiger) und prüft sie über die Lese-Methode davor.
func (o *comObj) putBool(slot int, v bool) error {
	if err := hresult(o.call(slot, boolArg(v))); err != nil {
		return err
	}
	got, err := o.getInt(slot - 1)
	if err != nil {
		return err
	}
	if (got != 0) != v {
		return fmt.Errorf("Einstellung %d nicht übernommen", slot)
	}
	return nil
}

// callStrings ruft eine Methode mit Text-Argumenten (vorn) und weiteren Werten.
func (o *comObj) callStrings(slot int, strs []string, rest ...uintptr) error {
	args := make([]uintptr, 0, len(strs)+len(rest))
	keep := make([]*uint16, 0, len(strs))
	for _, s := range strs {
		p, err := windows.UTF16PtrFromString(s)
		if err != nil {
			return err
		}
		keep = append(keep, p)
		args = append(args, uintptr(unsafe.Pointer(p)))
	}
	args = append(args, rest...)
	err := hresult(o.call(slot, args...))
	runtime.KeepAlive(keep)
	return err
}

// comHandler ist ein Ereignis- oder Rückmelde-Objekt für WebView2 (IUnknown + Invoke mit zwei Argumenten).
// a ist bei Ereignissen der Absender, bei Rückmeldungen das HRESULT; b das Argument- bzw. Ergebnisobjekt.
type comHandler struct {
	vtbl *handlerVtbl
	fn   func(a uintptr, b *comObj) uintptr
}

type handlerVtbl struct{ qi, addRef, release, invoke uintptr }

var (
	handlerTable = &handlerVtbl{
		qi:      windows.NewCallback(handlerQI),
		addRef:  windows.NewCallback(func(*comHandler) uintptr { return 1 }),
		release: windows.NewCallback(func(*comHandler) uintptr { return 1 }),
		invoke:  windows.NewCallback(handlerInvoke),
	}
	// keepHandlers hält die Objekte am Leben: WebView2 kennt nur ihre Adresse.
	keepHandlers []*comHandler
)

func handlerQI(this *comHandler, riid *windows.GUID, ppv **comHandler) uintptr {
	if ppv == nil {
		return ePointer
	}
	if riid != nil && *riid == iidIUnknown {
		*ppv = this
		return 0
	}
	*ppv = nil
	return eNoInterface
}

// handlerInvoke fängt jede Panik ab: ein Fehler in einem Ereignis darf das Programm nicht beenden.
func handlerInvoke(this *comHandler, a uintptr, b *comObj) (r uintptr) {
	defer func() {
		if p := recover(); p != nil {
			logf("Fehler in einem WebView2-Ereignis: %v", p)
			r = 0
		}
	}()
	return this.fn(a, b)
}

func newHandler(fn func(a uintptr, b *comObj) uintptr) *comHandler {
	h := &comHandler{vtbl: handlerTable, fn: fn}
	keepHandlers = append(keepHandlers, h)
	return h
}

func (h *comHandler) ptr() uintptr { return uintptr(unsafe.Pointer(h)) }
