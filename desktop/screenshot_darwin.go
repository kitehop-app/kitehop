//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>

typedef struct {
    NSRect frame;
    NSWindowStyleMask style;
    NSWindowLevel level;
    NSWindowTitleVisibility visibility;
    BOOL shadow, movable, transparent;
} KHShotStyle;

static char khShotTitle;

static bool khShotWindowMatches(void *ptr, bool shown) {
    NSWindow *w = (NSWindow *)ptr;
    return w && w.visible == shown;
}

static void khRestoreShot(void *ptr, KHShotStyle saved) {
    NSWindow *w = (NSWindow *)ptr;
    if (!w) return;
    @autoreleasepool {
        NSResponder *responder = [w.firstResponder retain];
        w.level = saved.level;
        w.styleMask = saved.style;
        w.titlebarAppearsTransparent = saved.transparent;
        w.titleVisibility = saved.visibility;
        NSString *title = objc_getAssociatedObject(w, &khShotTitle);
        if (title) w.title = title;
        objc_setAssociatedObject(w, &khShotTitle, nil, OBJC_ASSOCIATION_COPY_NONATOMIC);
        w.movable = saved.movable;
        w.hasShadow = saved.shadow;
        [w setFrame:saved.frame display:YES animate:NO];
        [w makeFirstResponder:responder];
        [responder release];
    }
}

// Native fullscreen creates a new Space asynchronously. Use the same Wails
// WebviewWindow (which accepts key events even when borderless) in place.
// Do not alter application presentation options or join other Spaces.
static int khPresentShot(void *ptr, unsigned int display, KHShotStyle *saved) {
    NSWindow *w = (NSWindow *)ptr;
    if (!w || !w.canBecomeKeyWindow || !w.visible) return 0;
    @autoreleasepool {
        NSScreen *target = nil;
        for (NSScreen *s in [NSScreen screens]) {
            if ([s.deviceDescription[@"NSScreenNumber"] unsignedIntValue] == display) {
                target = s;
                break;
            }
        }
        if (!target) return 0;
        *saved = (KHShotStyle){w.frame,w.styleMask,w.level,w.titleVisibility,
                               w.hasShadow,w.movable,w.titlebarAppearsTransparent};
        objc_setAssociatedObject(w, &khShotTitle, w.title, OBJC_ASSOCIATION_COPY_NONATOMIC);
        NSResponder *responder = [w.firstResponder retain];
        w.styleMask = NSWindowStyleMaskBorderless | (saved->style & NSWindowStyleMaskClosable);
        w.movable = NO;
        w.hasShadow = NO;
        w.level = NSMainMenuWindowLevel + 1;
        [w setFrame:target.frame display:YES animate:NO];
        [w makeKeyAndOrderFront:nil];
        [w makeFirstResponder:responder];
        [responder release];
        if (!w.canBecomeKeyWindow || !NSEqualRects(w.frame, target.frame)) {
            khRestoreShot(ptr, *saved);
            return 0;
        }
        return 1;
    }
}
*/
import "C"

import (
	"strconv"

	"github.com/kitehop-app/kitehop/desktop/internal/capture"
	"github.com/kitehop-app/kitehop/desktop/internal/screenguide"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func dismissScreenGuide(win application.Window) {
	screenguide.Close(win.NativeWindow())
}

// Wails derives IsVisible from occlusionState, which can lag orderOut
// and treats a covered window as hidden. Match AppKit window order instead.
func shotWindowMatches(win application.Window, shown bool) bool {
	return bool(C.khShotWindowMatches(win.NativeWindow(), C.bool(shown)))
}

func presentOnDisplay(win application.Window, screen capture.Display) (func(), error) {
	if win.IsFullscreen() {
		// Keep the user's existing fullscreen Space intact.
		win.Focus()
		return nil, nil
	}
	id, err := strconv.ParseUint(screen.ID, 10, 32)
	if err != nil {
		return nil, capture.ErrNoDisplay
	}
	var saved C.KHShotStyle
	if C.khPresentShot(win.NativeWindow(), C.uint(id), &saved) == 0 {
		return nil, capture.ErrUnavailable
	}
	win.Focus()
	return func() { C.khRestoreShot(win.NativeWindow(), saved) }, nil
}
