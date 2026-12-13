//go:build darwin && cgo

package main

// The Cocoa half of the macOS shell: windows with WKWebView, the menu bar icon, the app
// menu (Edit menu included, or ⌘C/⌘V wouldn't work in text fields), the folder picker,
// the clipboard and sounds. Everything that touches AppKit runs on the main thread;
// calls from Go goroutines hop there with dispatch_async.

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

extern void goMenuAction(int action);
extern void goWindowClosed(char *key);
extern int goMainShouldHide(void);
extern void goReopen(void);
extern void goTerminate(void);

static NSString *TNStr(const char *s) { return s ? [NSString stringWithUTF8String:s] : @""; }

@interface TNWindowCtl : NSObject <NSWindowDelegate, WKNavigationDelegate, WKUIDelegate>
@property (strong) NSWindow *window;
@property (strong) WKWebView *web;
@property (copy) NSString *key;
@end

@interface TNApp : NSObject <NSApplicationDelegate>
@property (strong) NSMutableDictionary<NSString *, TNWindowCtl *> *windows;
@property (strong) NSStatusItem *status;
@property (strong) NSMenuItem *statusLine;
@property (strong) NSImage *icon;
@end

static TNApp *tnApp;

static BOOL isLocal(NSURL *u) {
	NSString *h = u.host;
	return [u.scheme isEqualToString:@"about"] || [h isEqualToString:@"127.0.0.1"] || [h isEqualToString:@"localhost"];
}

@implementation TNWindowCtl
- (BOOL)windowShouldClose:(NSWindow *)sender {
	if ([self.key isEqualToString:@"main"]) {
		if (goMainShouldHide()) {
			[sender orderOut:nil];
			[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
		} else {
			goMenuAction(9); // quit
		}
		return NO;
	}
	return YES;
}
- (void)windowWillClose:(NSNotification *)n {
	if ([self.key isEqualToString:@"main"]) return;
	goWindowClosed((char *)self.key.UTF8String);
	[tnApp.windows removeObjectForKey:self.key];
}
// links to other sites open in the default browser, never inside Tornado's windows
- (void)webView:(WKWebView *)w decidePolicyForNavigationAction:(WKNavigationAction *)a decisionHandler:(void (^)(WKNavigationActionPolicy))h {
	NSURL *u = a.request.URL;
	if (u && !isLocal(u)) {
		[[NSWorkspace sharedWorkspace] openURL:u];
		h(WKNavigationActionPolicyCancel);
		return;
	}
	h(WKNavigationActionPolicyAllow);
}
- (WKWebView *)webView:(WKWebView *)w createWebViewWithConfiguration:(WKWebViewConfiguration *)c forNavigationAction:(WKNavigationAction *)a windowFeatures:(WKWindowFeatures *)f {
	if (a.request.URL) [[NSWorkspace sharedWorkspace] openURL:a.request.URL];
	return nil;
}
- (void)webViewDidClose:(WKWebView *)w { [self.window performClose:nil]; }
- (void)webView:(WKWebView *)w runJavaScriptAlertPanelWithMessage:(NSString *)m initiatedByFrame:(WKFrameInfo *)f completionHandler:(void (^)(void))h {
	NSAlert *al = [NSAlert new]; al.messageText = @"Tornado"; al.informativeText = m; [al runModal]; h();
}
- (void)webView:(WKWebView *)w runJavaScriptConfirmPanelWithMessage:(NSString *)m initiatedByFrame:(WKFrameInfo *)f completionHandler:(void (^)(BOOL))h {
	NSAlert *al = [NSAlert new]; al.messageText = @"Tornado"; al.informativeText = m;
	[al addButtonWithTitle:@"OK"]; [al addButtonWithTitle:@"Cancel"];
	h([al runModal] == NSAlertFirstButtonReturn);
}
@end

static TNWindowCtl *makeWindow(NSString *key, NSString *url, CGFloat w, CGFloat h, BOOL main, BOOL center) {
	// never larger than the screen (minus the menu bar and Dock), or the title bar ends up out of reach
	NSRect vis = NSScreen.mainScreen.visibleFrame;
	if (vis.size.width > 0) { w = MIN(w, vis.size.width - 16); h = MIN(h, vis.size.height - 16); }
	NSWindowStyleMask m = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable;
	if (main) m |= NSWindowStyleMaskResizable;
	NSWindow *win = [[NSWindow alloc] initWithContentRect:NSMakeRect(0, 0, w, h) styleMask:m backing:NSBackingStoreBuffered defer:NO];
	win.title = @"Tornado";
	win.releasedWhenClosed = NO;
	WKWebViewConfiguration *cfg = [WKWebViewConfiguration new];
	WKWebView *web = [[WKWebView alloc] initWithFrame:NSMakeRect(0, 0, w, h) configuration:cfg];
	web.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
	TNWindowCtl *c = [TNWindowCtl new];
	c.window = win; c.web = web; c.key = key;
	web.navigationDelegate = c; web.UIDelegate = c;
	win.delegate = c;
	win.contentView = web;
	if (main) {
		win.minSize = NSMakeSize(MIN(860, w), MIN(560, h));
		win.frameAutosaveName = @"TornadoMain";
		if (![win setFrameUsingName:@"TornadoMain"]) [win center];
	} else if (center) {
		[win center];
		win.level = NSFloatingWindowLevel; // above the browser, like IDM's dialog
	} else {
		// progress windows stack up from the bottom-right corner
		NSRect vf = NSScreen.mainScreen.visibleFrame;
		CGFloat off = (CGFloat)((tnApp.windows.count % 6) * 28);
		[win setFrameOrigin:NSMakePoint(NSMaxX(vf) - w - 24 - off, NSMinY(vf) + 24 + off)];
	}
	[web loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:url]]];
	tnApp.windows[key] = c;
	return c;
}

static void bringFront(NSWindow *w) {
	[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
	if (w.miniaturized) [w deminiaturize:nil];
	[w makeKeyAndOrderFront:nil];
	[NSApp activateIgnoringOtherApps:YES];
}

@implementation TNApp
- (void)menu:(NSMenuItem *)it { goMenuAction((int)it.tag); }
- (BOOL)applicationShouldHandleReopen:(NSApplication *)a hasVisibleWindows:(BOOL)v { goReopen(); return NO; }
// logging out or shutting down: save the list, then let macOS go on (never block it)
- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)a {
	goTerminate();
	return NSTerminateNow;
}
@end

static NSMenuItem *item(NSMenu *m, NSString *t, SEL a, NSString *k, int tag) {
	NSMenuItem *i = [m addItemWithTitle:t action:a keyEquivalent:k];
	if (tag) { i.target = tnApp; i.tag = tag; }
	return i;
}

static void buildMenus(void) {
	NSMenu *bar = [NSMenu new];
	NSMenu *app = [NSMenu new];
	item(app, @"About Tornado", @selector(orderFrontStandardAboutPanel:), @"", 0);
	[app addItem:NSMenuItem.separatorItem];
	item(app, @"Settings…", @selector(menu:), @",", 5);
	[app addItem:NSMenuItem.separatorItem];
	item(app, @"Hide Tornado", @selector(hide:), @"h", 0);
	NSMenuItem *ho = item(app, @"Hide Others", @selector(hideOtherApplications:), @"h", 0);
	ho.keyEquivalentModifierMask = NSEventModifierFlagCommand | NSEventModifierFlagOption;
	[app addItem:NSMenuItem.separatorItem];
	item(app, @"Quit Tornado", @selector(menu:), @"q", 9);
	[bar addItemWithTitle:@"" action:nil keyEquivalent:@""].submenu = app;

	NSMenu *file = [[NSMenu alloc] initWithTitle:@"File"];
	item(file, @"Add Download…", @selector(menu:), @"n", 2);
	item(file, @"Close Window", @selector(performClose:), @"w", 0);
	[bar addItemWithTitle:@"File" action:nil keyEquivalent:@""].submenu = file;

	NSMenu *edit = [[NSMenu alloc] initWithTitle:@"Edit"];
	item(edit, @"Undo", @selector(undo:), @"z", 0);
	NSMenuItem *redo = item(edit, @"Redo", @selector(redo:), @"z", 0);
	redo.keyEquivalentModifierMask = NSEventModifierFlagCommand | NSEventModifierFlagShift;
	[edit addItem:NSMenuItem.separatorItem];
	item(edit, @"Cut", @selector(cut:), @"x", 0);
	item(edit, @"Copy", @selector(copy:), @"c", 0);
	item(edit, @"Paste", @selector(paste:), @"v", 0);
	item(edit, @"Select All", @selector(selectAll:), @"a", 0);
	[bar addItemWithTitle:@"Edit" action:nil keyEquivalent:@""].submenu = edit;

	NSMenu *dl = [[NSMenu alloc] initWithTitle:@"Downloads"];
	item(dl, @"Pause All", @selector(menu:), @"", 3);
	item(dl, @"Resume All", @selector(menu:), @"", 4);
	[bar addItemWithTitle:@"Downloads" action:nil keyEquivalent:@""].submenu = dl;

	NSMenu *win = [[NSMenu alloc] initWithTitle:@"Window"];
	item(win, @"Minimize", @selector(performMiniaturize:), @"m", 0);
	item(win, @"Zoom", @selector(performZoom:), @"", 0);
	[bar addItemWithTitle:@"Window" action:nil keyEquivalent:@""].submenu = win;
	NSApp.windowsMenu = win;
	NSApp.mainMenu = bar;

	// the menu bar icon (IDM's tray icon)
	tnApp.status = [NSStatusBar.systemStatusBar statusItemWithLength:NSVariableStatusItemLength];
	NSImage *img = [tnApp.icon copy];
	img.size = NSMakeSize(18, 18);
	tnApp.status.button.image = img;
	tnApp.status.button.imagePosition = NSImageLeft;
	tnApp.status.button.toolTip = @"Tornado";
	NSMenu *sm = [NSMenu new];
	tnApp.statusLine = [sm addItemWithTitle:@"No downloads running" action:nil keyEquivalent:@""];
	tnApp.statusLine.enabled = NO;
	[sm addItem:NSMenuItem.separatorItem];
	item(sm, @"Open Tornado", @selector(menu:), @"", 1);
	item(sm, @"Add Download…", @selector(menu:), @"", 2);
	[sm addItem:NSMenuItem.separatorItem];
	item(sm, @"Pause All", @selector(menu:), @"", 3);
	item(sm, @"Resume All", @selector(menu:), @"", 4);
	[sm addItem:NSMenuItem.separatorItem];
	item(sm, @"Quit Tornado", @selector(menu:), @"", 9);
	tnApp.status.menu = sm;
}

static void tn_run(int background, const char *mainURL, const void *icon, int iconLen) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		tnApp = [TNApp new];
		tnApp.windows = [NSMutableDictionary new];
		tnApp.icon = [[NSImage alloc] initWithData:[NSData dataWithBytes:icon length:iconLen]];
		NSApp.delegate = tnApp;
		if (!NSBundle.mainBundle.bundleIdentifier) NSApp.applicationIconImage = tnApp.icon; // run outside an .app
		buildMenus();
		TNWindowCtl *m = makeWindow(@"main", TNStr(mainURL), 1180, 760, YES, NO);
		if (background) {
			[NSApp setActivationPolicy:NSApplicationActivationPolicyAccessory];
		} else {
			[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
			bringFront(m.window);
		}
		[NSApp run];
	}
}

static void onMain(dispatch_block_t b) {
	if (NSThread.isMainThread) b(); else dispatch_async(dispatch_get_main_queue(), b);
}

static void tn_show_main(const char *js) {
	NSString *j = js ? TNStr(js) : nil;
	onMain(^{
		TNWindowCtl *m = tnApp.windows[@"main"];
		if (!m) return;
		bringFront(m.window);
		if (j.length) [m.web evaluateJavaScript:j completionHandler:nil];
	});
}

static void tn_open_window(const char *key, const char *url, int w, int h, int center) {
	NSString *k = TNStr(key), *u = TNStr(url);
	onMain(^{
		TNWindowCtl *c = tnApp.windows[k];
		if (c) {
			[c.web evaluateJavaScript:@"window.tornadoRefresh && tornadoRefresh()" completionHandler:nil];
		} else {
			c = makeWindow(k, u, w, h, NO, center != 0);
		}
		bringFront(c.window);
	});
}

static void tn_close_window(const char *key) {
	NSString *k = TNStr(key);
	onMain(^{ [tnApp.windows[k].window close]; });
}

static void tn_set_status(const char *line, const char *title) {
	NSString *l = TNStr(line), *t = TNStr(title);
	onMain(^{
		tnApp.statusLine.title = l;
		tnApp.status.button.title = t;
		tnApp.status.button.toolTip = l;
	});
}

static void tn_stop(void) {
	onMain(^{
		for (TNWindowCtl *c in tnApp.windows.allValues) [c.window orderOut:nil];
		[NSApp stop:nil];
		// -stop: takes effect after the next event: post one
		NSEvent *e = [NSEvent otherEventWithType:NSEventTypeApplicationDefined location:NSZeroPoint modifierFlags:0
			timestamp:0 windowNumber:0 context:nil subtype:0 data1:0 data2:0];
		[NSApp postEvent:e atStart:YES];
	});
}

// returns a malloc'd path, or NULL when cancelled
static char *tn_pick_folder(const char *current) {
	__block char *out = NULL;
	NSString *cur = TNStr(current);
	dispatch_block_t b = ^{
		NSOpenPanel *p = [NSOpenPanel openPanel];
		p.canChooseDirectories = YES; p.canChooseFiles = NO; p.canCreateDirectories = YES;
		p.prompt = @"Choose";
		if (cur.length) p.directoryURL = [NSURL fileURLWithPath:cur];
		[NSApp activateIgnoringOtherApps:YES];
		if ([p runModal] == NSModalResponseOK) out = strdup(p.URL.path.UTF8String);
	};
	if (NSThread.isMainThread) b(); else dispatch_sync(dispatch_get_main_queue(), b);
	return out;
}

static long tn_clip_count(void) { return (long)NSPasteboard.generalPasteboard.changeCount; }

static char *tn_clip_read(void) {
	NSString *s = [NSPasteboard.generalPasteboard stringForType:NSPasteboardTypeString];
	return s ? strdup(s.UTF8String) : NULL;
}

static void tn_clip_write(const char *s) {
	NSString *v = TNStr(s);
	onMain(^{
		[NSPasteboard.generalPasteboard clearContents];
		[NSPasteboard.generalPasteboard setString:v forType:NSPasteboardTypeString];
	});
}

static void tn_sound(const char *name) {
	NSString *n = TNStr(name);
	onMain(^{ [[NSSound soundNamed:n] play]; });
}
*/
import "C"

import (
	"unsafe"
)

func cRun(background bool, mainURL string, icon []byte) {
	u := C.CString(mainURL)
	defer C.free(unsafe.Pointer(u))
	bg := C.int(0)
	if background {
		bg = 1
	}
	C.tn_run(bg, u, C.CBytes(icon), C.int(len(icon)))
}

func cShowMain(js string) {
	var p *C.char
	if js != "" {
		p = C.CString(js)
		defer C.free(unsafe.Pointer(p))
	}
	C.tn_show_main(p)
}

func cOpenWindow(key, url string, w, h int, center bool) {
	k, u := C.CString(key), C.CString(url)
	defer C.free(unsafe.Pointer(k))
	defer C.free(unsafe.Pointer(u))
	c := C.int(0)
	if center {
		c = 1
	}
	C.tn_open_window(k, u, C.int(w), C.int(h), c)
}

func cCloseWindow(key string) {
	k := C.CString(key)
	defer C.free(unsafe.Pointer(k))
	C.tn_close_window(k)
}

func cSetStatus(line, title string) {
	l, t := C.CString(line), C.CString(title)
	defer C.free(unsafe.Pointer(l))
	defer C.free(unsafe.Pointer(t))
	C.tn_set_status(l, t)
}

func cStop() { C.tn_stop() }

func cPickFolder(current string) string {
	c := C.CString(current)
	defer C.free(unsafe.Pointer(c))
	p := C.tn_pick_folder(c)
	if p == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p)
}

func cClipCount() int64 { return int64(C.tn_clip_count()) }

func cClipRead() string {
	p := C.tn_clip_read()
	if p == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p)
}

func cClipWrite(s string) {
	c := C.CString(s)
	defer C.free(unsafe.Pointer(c))
	C.tn_clip_write(c)
}

func cSound(name string) {
	c := C.CString(name)
	defer C.free(unsafe.Pointer(c))
	C.tn_sound(c)
}
