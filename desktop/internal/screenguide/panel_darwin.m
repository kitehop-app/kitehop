//go:build darwin && cgo

#import <Cocoa/Cocoa.h>

// Quartz uses the top left of the primary screen. AppKit uses its bottom
// left. Select only the frontmost regular Settings window, then follow its ID
// so closing it cannot move the guide to another window.
static NSRect settingsRect(NSArray *windows, pid_t pid, CGFloat primaryTop, CGWindowID *target) {
    for (NSDictionary *w in windows) {
        if ([w[(__bridge id)kCGWindowOwnerPID] intValue] != pid) continue;
        CGWindowID number = [w[(__bridge id)kCGWindowNumber] unsignedIntValue];
        if (!number || (*target && number != *target) ||
            ![w[(__bridge id)kCGWindowIsOnscreen] boolValue] ||
            [w[(__bridge id)kCGWindowLayer] intValue] != 0 ||
            [w[(__bridge id)kCGWindowAlpha] doubleValue] <= 0) continue;
        CFDictionaryRef bounds = (__bridge CFDictionaryRef)w[(__bridge id)kCGWindowBounds];
        CGRect rect;
        if (!bounds || !CGRectMakeWithDictionaryRepresentation(bounds, &rect)) continue;
        if (rect.size.width < 460 || rect.size.height < 300) continue;
        *target = number;
        rect.origin.y = primaryTop - CGRectGetMaxY(rect);
        return rect;
    }
    return NSZeroRect;
}

static NSRect guideRect(NSRect settings, NSRect visible, NSSize size) {
    const CGFloat gap = 12;
    NSRect work = NSInsetRect(visible, gap, gap);
    if (size.width > NSWidth(work) || size.height > NSHeight(work)) return NSZeroRect;
    CGFloat x = NSMaxX(settings) + gap;
    CGFloat y = MIN(NSMaxY(work), NSMaxY(settings)) - size.height;
    y = MAX(y, NSMinY(work));
    if (x + size.width > NSMaxX(work)) {
        x = NSMinX(settings) - gap - size.width;
        if (x < NSMinX(work)) {
            // Prefer a free strip. When maximized, overlap the sidebar
            // instead of the controls on the right.
            x = NSMinX(work);
            if (NSMinY(settings) - gap - size.height >= NSMinY(work)) {
                y = NSMinY(settings) - gap - size.height;
            } else if (NSMaxY(settings) + gap + size.height <= NSMaxY(work)) {
                y = NSMaxY(settings) + gap;
            }
        }
    }
    x = MIN(NSMaxX(work) - size.width, MAX(NSMinX(work), x));
    y = MIN(NSMaxY(work) - size.height, MAX(NSMinY(work), y));
    return NSMakeRect(x, y, size.width, size.height);
}

@interface KHScreenGuide : NSPanel
@property (weak) NSWindow *owner;
@property (strong) NSTimer *timer;
@property NSTimeInterval deadline;
@property pid_t settingsPID;
@property CGWindowID target;
@property NSRect anchor;
@end

// One active settings request per application. All accesses are on the main thread.
static KHScreenGuide *currentGuide;

@implementation KHScreenGuide
- (BOOL)canBecomeKeyWindow { return NO; }
- (BOOL)canBecomeMainWindow { return NO; }

- (instancetype)initWithOwner:(NSWindow *)owner chinese:(BOOL)zh {
    const CGFloat width = 300;
    self = [super initWithContentRect:NSMakeRect(0, 0, width, 1)
                            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable |
                                      NSWindowStyleMaskNonactivatingPanel
                              backing:NSBackingStoreBuffered defer:YES];
    if (!self) return nil;
    _owner = owner;
    self.title = @"KiteHop";
    self.releasedWhenClosed = NO;
    self.hidesOnDeactivate = NO;
    self.excludedFromWindowsMenu = YES;
    self.movableByWindowBackground = YES;
    self.level = NSFloatingWindowLevel;
    self.collectionBehavior = NSWindowCollectionBehaviorTransient | NSWindowCollectionBehaviorIgnoresCycle |
                              NSWindowCollectionBehaviorMoveToActiveSpace | NSWindowCollectionBehaviorFullScreenAuxiliary;
    self.animationBehavior = NSWindowAnimationBehaviorNone;

    NSVisualEffectView *body = [NSVisualEffectView new];
    body.material = NSVisualEffectMaterialPopover;
    body.state = NSVisualEffectStateActive;
    const CGFloat inset = 18, textX = inset + 26;
    NSButton *back = [NSButton buttonWithTitle:zh ? @"返回 KiteHop" : @"Back to KiteHop"
                                        target:self action:@selector(returnToOwner:)];
    [back sizeToFit];
    back.frameOrigin = NSMakePoint(width - inset - NSWidth(back.frame), inset - 4);
    [body addSubview:back];
    CGFloat y = NSMaxY(back.frame) + 12;
    NSArray *steps = zh ? @[@"打开 KiteHop 旁的开关。找不到时，点「+」选择 KiteHop.app。",
                              @"如果系统提示，请退出并重新打开 KiteHop。",
                              @"返回 KiteHop，点击「继续截图」。"]
                         : @[@"Turn on KiteHop. If it’s missing, click + and select KiteHop.app.",
                              @"If prompted, quit and reopen KiteHop.",
                              @"Return to KiteHop and click “Continue screenshot”."];
    for (NSInteger i = steps.count - 1; i >= 0; i--) {
        NSTextField *text = [NSTextField wrappingLabelWithString:steps[i]];
        text.font = [NSFont systemFontOfSize:13];
        text.preferredMaxLayoutWidth = width - textX - inset;
        CGFloat height = ceil(text.intrinsicContentSize.height);
        text.frame = NSMakeRect(textX, y, text.preferredMaxLayoutWidth, height);
        [body addSubview:text];
        NSString *symbol = [NSString stringWithFormat:@"%ld.circle.fill", (long)i+1];
        NSImageView *number = [NSImageView imageViewWithImage:[NSImage imageWithSystemSymbolName:symbol accessibilityDescription:nil]];
        number.contentTintColor = NSColor.controlAccentColor;
        number.imageScaling = NSImageScaleProportionallyUpOrDown;
        number.frame = NSMakeRect(inset, y + height - 17, 18, 18);
        [body addSubview:number];
        y += height + 12;
    }
    NSTextField *heading = [NSTextField labelWithString:zh ? @"允许 KiteHop 截图" : @"Allow KiteHop to take screenshots"];
    heading.font = [NSFont systemFontOfSize:15 weight:NSFontWeightSemibold];
    [heading sizeToFit];
    heading.frameOrigin = NSMakePoint(inset, y + 2);
    [body addSubview:heading];
    [self setContentSize:NSMakeSize(width, NSMaxY(heading.frame) + inset)];
    self.contentView = body;
    return self;
}

- (void)close {
    [_timer invalidate];
    _timer = nil;
    [NSNotificationCenter.defaultCenter removeObserver:self];
    [NSWorkspace.sharedWorkspace.notificationCenter removeObserver:self];
    [super close];
    if (currentGuide == self) currentGuide = nil;
}

- (void)returnToOwner:(id)sender {
    NSWindow *owner = self.owner;
    [self close];
    if (owner.visible) {
        // The button is in a nonactivating panel. Only this explicit
        // action should bring the app in front of System Settings.
        [NSApp activateIgnoringOtherApps:YES];
        [owner makeKeyAndOrderFront:nil];
    }
}

- (void)ownerClosing:(NSNotification *)note {
    [self close];
}

- (void)appChanged:(NSNotification *)note {
    NSRunningApplication *app = note.userInfo[NSWorkspaceApplicationKey];
    if (![app.bundleIdentifier isEqualToString:@"com.apple.systempreferences"]) [self close];
}

- (void)refresh:(NSTimer *)timer {
    if (!self.owner.visible || self.owner.miniaturized) {
        [self close];
        return;
    }
    NSRunningApplication *front = NSWorkspace.sharedWorkspace.frontmostApplication;
    BOOL waiting = !_target && NSProcessInfo.processInfo.systemUptime < _deadline;
    if (![front.bundleIdentifier isEqualToString:@"com.apple.systempreferences"] ||
        (_settingsPID && _settingsPID != front.processIdentifier)) {
        if (!waiting || _settingsPID) [self close];
        return;
    }
    _settingsPID = front.processIdentifier;
    CGWindowListOption options = _target ? kCGWindowListOptionIncludingWindow :
        kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements;
    NSArray *windows = CFBridgingRelease(CGWindowListCopyWindowInfo(options, _target));
    NSArray<NSScreen *> *screens = NSScreen.screens;
    NSRect settings = settingsRect(windows, _settingsPID, NSMaxY(screens.firstObject.frame), &_target);
    if (NSIsEmptyRect(settings)) {
        if (!waiting) [self close];
        return;
    }
    CGFloat bestArea = 0;
    NSRect visible = NSZeroRect;
    for (NSScreen *screen in screens) {
        NSRect overlap = NSIntersectionRect(settings, screen.frame);
        CGFloat area = NSWidth(overlap) * NSHeight(overlap);
        if (area > bestArea) {
            bestArea = area;
            visible = screen.visibleFrame;
        }
    }
    NSRect anchor = guideRect(settings, visible, self.frame.size);
    if (NSIsEmptyRect(anchor)) {
        [self close];
        return;
    }
    // Preserve the user's own placement until Settings itself moves.
    if (!NSEqualRects(_anchor, anchor)) {
        _anchor = anchor;
        [self setFrameOrigin:anchor.origin];
    }
    if (!self.visible) [self orderFrontRegardless];
}

- (void)watch {
    [NSNotificationCenter.defaultCenter addObserver:self selector:@selector(ownerClosing:)
        name:NSWindowWillCloseNotification object:self.owner];
    [NSWorkspace.sharedWorkspace.notificationCenter addObserver:self selector:@selector(appChanged:)
        name:NSWorkspaceDidActivateApplicationNotification object:nil];
    // Settings may still be launching. Once attached, losing the window
    // always ends the guide rather than waiting for a future Settings visit.
    _deadline = NSProcessInfo.processInfo.systemUptime + 10;
    _timer = [NSTimer scheduledTimerWithTimeInterval:0.3 target:self selector:@selector(refresh:)
                                           userInfo:nil repeats:YES];
    _timer.tolerance = 0.05;
}
@end

bool kh_guide_open(void *ptr, bool zh) {
    if (!ptr || !NSThread.isMainThread) return false;
    if (@available(macOS 14.0, *)) {
        @autoreleasepool {
            NSWindow *owner = (__bridge NSWindow *)ptr;
            if (!owner.visible || owner.miniaturized) return false;
            [currentGuide close];
            NSURL *url = [NSURL URLWithString:@"x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture"];
            if (![NSWorkspace.sharedWorkspace openURL:url]) return false;
            currentGuide = [[KHScreenGuide alloc] initWithOwner:owner chinese:zh];
            [currentGuide watch];
            return true;
        }
    }
    return false;
}

void kh_guide_close(void *ptr) {
    if (!ptr || !NSThread.isMainThread) return;
    @autoreleasepool {
        if (currentGuide.owner == (__bridge NSWindow *)ptr) [currentGuide close];
    }
}
