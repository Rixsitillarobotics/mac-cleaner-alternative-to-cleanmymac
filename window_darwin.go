package main

import (
	"fmt"
	"structs"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type point struct {
	_    structs.HostLayout
	X, Y float64
}

type rect struct {
	_            structs.HostLayout
	Origin, Size point
}

func sel(s string) objc.SEL { return objc.RegisterName(s) }

func class(s string) objc.ID { return objc.ID(objc.GetClass(s)) }

func str(s string) objc.ID { return class("NSString").Send(sel("stringWithUTF8String:"), s) }

// openWindow shows the interface in a system WebKit view. It returns only on failure;
// closing the window ends the app.
func openWindow(address string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("window: %v", r)
		}
	}()
	for _, f := range []string{"AppKit", "WebKit"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+f+".framework/"+f, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return err
		}
	}
	class("NSAutoreleasePool").Send(sel("alloc")).Send(sel("init"))
	app := class("NSApplication").Send(sel("sharedApplication"))
	app.Send(sel("setActivationPolicy:"), 0)

	delegate, err := objc.RegisterClass("RinseDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{{
		Cmd: sel("applicationShouldTerminateAfterLastWindowClosed:"),
		Fn:  func(self objc.ID, _ objc.SEL, sender objc.ID) bool { return true },
	}})
	if err != nil {
		return err
	}
	app.Send(sel("setDelegate:"), objc.ID(delegate).Send(sel("alloc")).Send(sel("init")))
	addMenus(app)

	frame := rect{Size: point{X: 1120, Y: 760}}
	const titledClosableMiniResizable = 1 | 2 | 4 | 8
	win := class("NSWindow").Send(sel("alloc")).Send(sel("initWithContentRect:styleMask:backing:defer:"), frame, uint(titledClosableMiniResizable), uint(2), false)
	win.Send(sel("setTitle:"), str("Rinse"))
	win.Send(sel("setReleasedWhenClosed:"), false)
	win.Send(sel("setContentMinSize:"), point{X: 760, Y: 520})
	config := class("WKWebViewConfiguration").Send(sel("alloc")).Send(sel("init"))
	view := class("WKWebView").Send(sel("alloc")).Send(sel("initWithFrame:configuration:"), frame, config)
	if win == 0 || view == 0 {
		return fmt.Errorf("window: could not be created")
	}
	win.Send(sel("setContentView:"), view)
	request := class("NSURLRequest").Send(sel("requestWithURL:"), class("NSURL").Send(sel("URLWithString:"), str(address)))
	view.Send(sel("loadRequest:"), request)
	win.Send(sel("center"))
	win.Send(sel("makeKeyAndOrderFront:"), objc.ID(0))
	app.Send(sel("activateIgnoringOtherApps:"), true)
	app.Send(sel("run"))
	return nil
}

func addMenus(app objc.ID) {
	bar := class("NSMenu").Send(sel("alloc")).Send(sel("init"))
	menu := func(title string, items [][3]string) {
		m := class("NSMenu").Send(sel("alloc")).Send(sel("initWithTitle:"), str(title))
		for _, i := range items {
			m.Send(sel("addItemWithTitle:action:keyEquivalent:"), str(i[0]), sel(i[1]), str(i[2]))
		}
		holder := class("NSMenuItem").Send(sel("alloc")).Send(sel("init"))
		holder.Send(sel("setSubmenu:"), m)
		bar.Send(sel("addItem:"), holder)
	}
	menu("Rinse", [][3]string{{"About Rinse", "orderFrontStandardAboutPanel:", ""}, {"Hide Rinse", "hide:", "h"}, {"Quit Rinse", "terminate:", "q"}})
	menu("Edit", [][3]string{{"Cut", "cut:", "x"}, {"Copy", "copy:", "c"}, {"Paste", "paste:", "v"}, {"Select All", "selectAll:", "a"}})
	menu("Window", [][3]string{{"Minimize", "performMiniaturize:", "m"}, {"Close", "performClose:", "w"}})
	app.Send(sel("setMainMenu:"), bar)
}
