//go:build darwin

package desktop

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

const macWidth, macHeight = 960, 720

type macPoint struct{ X, Y float64 }
type macSize struct{ Width, Height float64 }
type macRect struct {
	Origin macPoint
	Size   macSize
}

func init() { runtime.LockOSThread() }

func send(target objc.ID, selector string, args ...any) objc.ID {
	return target.Send(objc.RegisterName(selector), args...)
}

func cocoaClass(name string) objc.ID { return objc.ID(objc.GetClass(name)) }

func cocoaString(text string) objc.ID {
	return send(cocoaClass("NSString"), "stringWithUTF8String:", strings.ReplaceAll(text, "\x00", ""))
}

func cocoaNew(class string) objc.ID { return send(send(cocoaClass(class), "alloc"), "init") }

type cocoaWindow struct {
	app, window, root, delegate, picker objc.ID
	fields                              []objc.ID
	actions                             []button
	queue                               dispatchQueue
	dispatchMu                          sync.Mutex
	closed                              bool
	documentHeight                      float64
}

func runWindow(ready func(window)) error {
	if _, err := purego.Dlopen("/System/Library/Frameworks/Cocoa.framework/Cocoa", purego.RTLD_GLOBAL|purego.RTLD_LAZY); err != nil {
		return err
	}
	pool := cocoaNew("NSAutoreleasePool")
	defer send(pool, "drain")
	w := &cocoaWindow{app: send(cocoaClass("NSApplication"), "sharedApplication")}
	class, err := objc.RegisterClass("WebAIFreeDesktopDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: objc.RegisterName("wafaClick:"), Fn: func(_ objc.ID, _ objc.SEL, sender objc.ID) { w.clicked(sender) }},
		{Cmd: objc.RegisterName("wafaDispatch:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) { w.queue.drain() }},
		{Cmd: objc.RegisterName("windowWillClose:"), Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
			w.dispatchMu.Lock()
			w.closed = true
			w.queue.close()
			w.dispatchMu.Unlock()
			send(w.app, "stop:", objc.ID(0))
		}},
	})
	if err != nil {
		return err
	}
	w.delegate = send(send(objc.ID(class), "alloc"), "init")
	defer func() {
		w.dispatchMu.Lock()
		defer w.dispatchMu.Unlock()
		w.closed = true
		w.queue.close()
		send(w.delegate, "release")
	}()
	send(w.app, "setActivationPolicy:", 0)
	w.window = send(send(cocoaClass("NSWindow"), "alloc"), "initWithContentRect:styleMask:backing:defer:", macRect{Size: macSize{macWidth, macHeight}}, 7, 2, false)
	defer send(w.window, "release")
	send(w.window, "setReleasedWhenClosed:", false)
	send(w.window, "setTitle:", cocoaString("Dagami AI Free v2.0.0 Alpha"))
	send(w.window, "setDelegate:", w.delegate)
	ready(w)
	send(w.window, "center")
	send(w.window, "makeKeyAndOrderFront:", objc.ID(0))
	send(w.app, "activateIgnoringOtherApps:", true)
	send(w.app, "run")
	return nil
}

func (w *cocoaWindow) post(job func()) {
	w.dispatchMu.Lock()
	defer w.dispatchMu.Unlock()
	if w.closed {
		return
	}
	if !w.queue.push(job) {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := cocoaNew("NSAutoreleasePool")
	defer send(pool, "drain")
	send(w.delegate, "performSelectorOnMainThread:withObject:waitUntilDone:", objc.RegisterName("wafaDispatch:"), objc.ID(0), false)
}

func (w *cocoaWindow) clicked(sender objc.ID) {
	index := objc.Send[int](sender, objc.RegisterName("tag"))
	selected := -1
	if w.picker != 0 {
		selected = objc.Send[int](w.picker, objc.RegisterName("indexOfSelectedItem"))
	}
	values := make([]string, len(w.fields))
	if len(w.fields) > 0 {
		send(w.window, "makeFirstResponder:", objc.ID(0))
	}
	for i, f := range w.fields {
		values[i] = objc.Send[string](send(f, "stringValue"), objc.RegisterName("UTF8String"))
	}
	if index >= 0 && index < len(w.actions) {
		w.actions[index].click(selected, values)
	}
}

func (w *cocoaWindow) add(widget objc.ID, frame macRect) {
	send(widget, "setFrame:", frame)
	send(w.root, "addSubview:", widget)
}

func (w *cocoaWindow) buttons(buttons []button, y float64) {
	x := 20.0
	for _, item := range buttons {
		width := float64(min(macWidth-40, max(94, utf8.RuneCountInString(item.label)*8+20)))
		if x+width > macWidth-20 {
			x, y = 20, y+34
		}
		widget := send(cocoaClass("NSButton"), "buttonWithTitle:target:action:", cocoaString(item.label), w.delegate, objc.RegisterName("wafaClick:"))
		send(widget, "setTag:", len(w.actions))
		w.actions = append(w.actions, item)
		w.add(widget, w.frame(x, y, width, 30))
		x += width + 6
	}
}

func (w *cocoaWindow) show(v view) {
	pool := cocoaNew("NSAutoreleasePool")
	defer send(pool, "drain")
	w.picker, w.actions, w.fields = 0, nil, nil
	actionY := float64(max(419, 173+len(v.fields)*68))
	rows := 1
	x := 20
	for _, item := range v.actions {
		width := min(macWidth-40, max(94, utf8.RuneCountInString(item.label)*8+20))
		if x+width > macWidth-20 {
			rows++
			x = 20
		}
		x += width + 6
	}
	w.documentHeight = float64(max(macHeight, int(actionY)+rows*34+30))
	w.root = cocoaNew("NSView")
	send(w.root, "setFrame:", macRect{Size: macSize{macWidth, w.documentHeight}})
	scroll := cocoaNew("NSScrollView")
	send(scroll, "setHasVerticalScroller:", true)
	send(scroll, "setHasHorizontalScroller:", true)
	send(scroll, "setDocumentView:", w.root)
	send(w.window, "setContentView:", scroll)
	send(scroll, "release")
	defer send(w.root, "release")
	w.buttons(v.nav, 15)
	title := send(cocoaClass("NSTextField"), "labelWithString:", cocoaString(v.title))
	send(title, "setFont:", send(cocoaClass("NSFont"), "boldSystemFontOfSize:", 20.0))
	w.add(title, w.frame(20, 62, 740, 28))
	detail := send(cocoaClass("NSTextField"), "wrappingLabelWithString:", cocoaString(v.detail))
	w.add(detail, w.frame(20, 100, 740, 44))
	if len(v.items) > 0 {
		w.picker = send(send(cocoaClass("NSPopUpButton"), "alloc"), "initWithFrame:pullsDown:", w.frame(20, 152, 740, 32), false)
		for i, item := range v.items {
			send(w.picker, "addItemWithTitle:", cocoaString(fmt.Sprintf("%d. %s", i+1, item)))
		}
		send(w.picker, "selectItemAtIndex:", v.selected)
		w.add(w.picker, w.frame(20, 152, 740, 32))
		send(w.picker, "release")
	}
	for i, f := range v.fields {
		y := float64(153 + i*68)
		label := send(cocoaClass("NSTextField"), "labelWithString:", cocoaString(f.label))
		entry := send(cocoaClass("NSTextField"), "textFieldWithString:", cocoaString(f.value))
		if f.private() {
			entry = send(cocoaClass("NSSecureTextField"), "textFieldWithString:", cocoaString(f.value))
		}
		w.add(label, w.frame(20, y, 740, 22))
		w.add(entry, w.frame(20, y+25, 740, 28))
		w.fields = append(w.fields, entry)
	}
	if v.report != "" {
		scroll := cocoaNew("NSScrollView")
		send(scroll, "setHasVerticalScroller:", true)
		send(scroll, "setBorderType:", 1)
		text := send(send(cocoaClass("NSTextView"), "alloc"), "initWithFrame:", macRect{Size: macSize{720, 252}})
		send(text, "setEditable:", false)
		send(text, "setVerticallyResizable:", true)
		send(text, "setString:", cocoaString(v.report))
		send(scroll, "setDocumentView:", text)
		w.add(scroll, w.frame(20, 148, 740, 256))
		send(text, "release")
		send(scroll, "release")
	}
	w.buttons(v.actions, actionY)
	if len(w.fields) > 0 {
		send(w.window, "makeFirstResponder:", w.fields[0])
	}
}

func (w *cocoaWindow) frame(x, y, width, height float64) macRect {
	return macRect{macPoint{x, w.documentHeight - y - height}, macSize{width, height}}
}
