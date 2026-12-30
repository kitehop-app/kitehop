//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <LocalAuthentication/LocalAuthentication.h>
#import <objc/runtime.h>
#import "lock.h"

@interface KHUnlockButton : NSButton
@end
@implementation KHUnlockButton
- (BOOL)acceptsFirstResponder { return YES; }
@end

// One controller per Wails window. All transitions (including replies from
// LocalAuthentication) are serialized on the AppKit thread.
@interface KHAppLock : NSObject
@property (weak) NSWindow *owner;
@property uintptr_t identity, request, selection;
@property BOOL enabled, locked, automatic, chinese, miniaturizing;
@property BOOL screenLocked, sessionInactive, sleeping;
@property NSTimeInterval returnBy;
@property (strong) LAContext *attempt;
@property (strong) NSSavePanel *pendingPanel;
@property (strong) NSView *content, *cover;
@property (weak) NSResponder *focus;
@property (strong) NSTextField *titleField, *detail;
@property (strong) NSButton *retry;
@end

@implementation KHAppLock
- (void)buildCover {
    NSView *cover = [[NSView alloc] initWithFrame:self.owner.contentView.bounds];
    cover.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
    NSBox *back = [[NSBox alloc] initWithFrame:cover.bounds];
    back.autoresizingMask = cover.autoresizingMask;
    back.boxType = NSBoxCustom;
    back.borderWidth = 0;
    back.fillColor = NSColor.windowBackgroundColor;
    [cover addSubview:back];

    NSImageView *icon = [NSImageView imageViewWithImage:NSApp.applicationIconImage];
    icon.imageScaling = NSImageScaleProportionallyUpOrDown;
    [icon.widthAnchor constraintEqualToConstant:72].active = YES;
    [icon.heightAnchor constraintEqualToConstant:72].active = YES;
    self.titleField = [NSTextField labelWithString:@""];
    self.titleField.font = [NSFont systemFontOfSize:21 weight:NSFontWeightSemibold];
    self.detail = [NSTextField labelWithString:@""];
    self.detail.textColor = NSColor.secondaryLabelColor;
    self.retry = [KHUnlockButton buttonWithTitle:@"" target:self action:@selector(retryUnlock:)];
    self.retry.keyEquivalent = @"\r";
    [self.retry.widthAnchor constraintGreaterThanOrEqualToConstant:104].active = YES;

    NSStackView *stack = [NSStackView stackViewWithViews:@[icon, self.titleField, self.detail, self.retry]];
    stack.orientation = NSUserInterfaceLayoutOrientationVertical;
    stack.alignment = NSLayoutAttributeCenterX;
    stack.spacing = 14;
    stack.translatesAutoresizingMaskIntoConstraints = NO;
    [cover addSubview:stack];
    [stack.centerXAnchor constraintEqualToAnchor:cover.centerXAnchor].active = YES;
    [stack.centerYAnchor constraintEqualToAnchor:cover.centerYAnchor].active = YES;
    self.cover = cover;
}

- (void)cancelSheet {
    uintptr_t token = self.selection;
    self.selection = 0;
    NSSavePanel *panel = self.pendingPanel;
    self.pendingPanel = nil;
    NSWindow *sheet = self.owner.attachedSheet;
    if (sheet) [self.owner endSheet:sheet returnCode:NSModalResponseCancel];
    // A remote save panel may not yet be in the window's sheet hierarchy.
    // Its completion can run synchronously during cancel:.
    if (panel && panel != sheet) [panel cancel:nil];
    if (token) kh_lock_selection(token, NULL);
}

- (NSSavePanel *)savePanel { return NSSavePanel.savePanel; }

- (void)choose:(NSString *)name token:(uintptr_t)token {
    if (!name.length || self.locked || self.attempt || self.selection || ![self ready]) {
        kh_lock_selection(token, NULL);
        return;
    }
    // Creating/configuring NSSavePanel can re-enter the main run loop.
    // Reserve the sole completion first. Cancellation consumes it exactly once.
    self.selection = token;
    NSSavePanel *panel = [self savePanel];
    if (self.selection != token) return;
    panel.canCreateDirectories = YES;
    panel.nameFieldStringValue = name;
    if (self.selection != token) return;
    if (!panel || self.locked || self.attempt || ![self ready]) {
        self.selection = 0;
        kh_lock_selection(token, NULL);
        return;
    }
    self.pendingPanel = panel;
    __weak KHAppLock *weakSelf = self;
    [panel beginSheetModalForWindow:self.owner completionHandler:^(NSModalResponse result) {
        KHAppLock *guard = weakSelf;
        if (guard.selection != token) return;
        NSString *path = result == NSModalResponseOK ? guard.pendingPanel.URL.path : nil;
        if (guard.selection != token) return;
        guard.selection = 0;
        guard.pendingPanel = nil;
        kh_lock_selection(token, guard.identity && !guard.locked ? (char *)path.UTF8String : NULL);
    }];
}

// Remove the whole web hierarchy from the window and its responder chain.
// Restoring the same hierarchy keeps drafts and the scroll position intact.
- (void)shield:(BOOL)show {
    NSWindow *window = self.owner;
    if (show) {
        if (!self.cover) [self buildCover];
        self.retry.hidden = self.detail.hidden = !self.locked;
        self.titleField.stringValue = !self.locked ? @"KiteHop" :
            (self.chinese ? @"KiteHop 已锁定" : @"KiteHop is locked");
        self.detail.stringValue = self.chinese ? @"使用触控 ID 或 Mac 登录密码解锁。" : @"Use Touch ID or your Mac login password.";
        self.retry.title = self.chinese ? @"解锁" : @"Unlock";
        if (!self.content) {
            self.content = window.contentView;
            self.focus = window.firstResponder;
            [window makeFirstResponder:nil];
            window.contentView = self.cover;
        }
        [self cancelSheet];
        [window recalculateKeyViewLoop];
        if (self.locked) [window makeFirstResponder:self.retry];
        [window displayIfNeeded];
    } else if (!show && self.content) {
        window.contentView = self.content;
        [window recalculateKeyViewLoop];
        if ([self.focus isKindOfClass:NSView.class] && [(NSView *)self.focus window] == window) {
            [window makeFirstResponder:self.focus];
        }
        self.content = nil;
        self.focus = nil;
    }
}

- (void)cancel {
    LAContext *context = self.attempt;
    self.returnBy = 0;
    self.attempt = nil;
    [context invalidate];
    uintptr_t request = self.request;
    self.request = 0;
    if (request) kh_lock_finish(request, KHCancelled);
    self.retry.enabled = YES;
}

- (void)protect {
    [self cancel];
    if (!self.identity || !self.enabled) return;
    self.automatic = YES;
    self.locked = YES;
    kh_lock_state(self.identity, true, false);
    [self shield:YES];
}

- (BOOL)presented {
    NSWindow *window = self.owner;
    return self.identity && !self.screenLocked && !self.sessionInactive && !self.sleeping &&
        !self.miniaturizing && !window.miniaturized && window.visible && !NSApp.hidden;
}

- (BOOL)ready {
    return [self presented] && NSApp.active && self.owner.keyWindow && !self.owner.attachedSheet;
}

- (void)finish:(LAContext *)context result:(int)result {
    if (!self.identity || !context || self.attempt != context) return;
    // LocalAuthentication can reply before its UI hands the window back.
    // Keep the shield and the same attempt until both focus signals return.
    // Hiding, switching apps, closing or cancelling retires it immediately.
    if (result == KHAccepted && ![self ready] && [self presented]) {
        if (self.returnBy) return;
        self.returnBy = NSProcessInfo.processInfo.systemUptime + 2;
        __weak KHAppLock *weakSelf = self;
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
            [weakSelf finish:context result:KHCancelled];
        });
        return;
    }
    self.returnBy = 0;
    self.attempt = nil;
    if (result == KHAccepted && ![self ready]) result = KHCancelled;
    if (self.request) {
        uintptr_t request = self.request;
        self.request = 0;
        // Go rechecks request cancellation and ownership, then commits the
        // preference. Storage failure leaves the previous policy in force.
        if (kh_lock_finish(request, result)) self.enabled = !self.enabled;
        return;
    }
    if (!self.locked) return;
    self.retry.enabled = YES;
    if (result == KHAccepted) {
        self.locked = NO;
        kh_lock_state(self.identity, false, false);
        [self shield:NO];
    } else {
        self.detail.stringValue = self.chinese ? @"尚未解锁，请重试。" : @"Still locked. Try again.";
    }
}

- (void)authenticate:(NSString *)reason {
    LAContext *context = [LAContext new];
    self.attempt = context;
    if (![context canEvaluatePolicy:LAPolicyDeviceOwnerAuthentication error:nil]) {
        [self finish:context result:KHUnavailable];
        return;
    }
    __weak KHAppLock *weakSelf = self;
    __weak LAContext *weakContext = context;
    [context evaluatePolicy:LAPolicyDeviceOwnerAuthentication localizedReason:reason reply:^(BOOL success, NSError *error) {
        int outcome = KHUnavailable;
        if (success) outcome = KHAccepted;
        else if (error.code == LAErrorUserCancel || error.code == LAErrorSystemCancel ||
                 error.code == LAErrorAppCancel) outcome = KHCancelled;
        dispatch_async(dispatch_get_main_queue(), ^{
            [weakSelf finish:weakContext result:outcome];
        });
    }];
}

- (void)showIfNeeded {
    if (self.returnBy) {
        if (NSProcessInfo.processInfo.systemUptime >= self.returnBy) [self finish:self.attempt result:KHCancelled];
        else if ([self ready]) [self finish:self.attempt result:KHAccepted];
        return;
    }
    if (!self.locked || !self.automatic || self.attempt || ![self ready]) return;
    self.automatic = NO;
    self.retry.enabled = NO;
    [self authenticate:self.chinese ? @"解锁 KiteHop" : @"Unlock KiteHop"];
}

- (void)retryUnlock:(id)sender {
    if (self.attempt || !self.locked) return;
    self.automatic = YES;
    [self showIfNeeded];
}

- (void)change:(BOOL)enabled request:(uintptr_t)request chinese:(BOOL)zh {
    if (self.attempt || self.selection) { kh_lock_finish(request, KHBusy); return; }
    if (self.locked || ![self ready] || enabled == self.enabled) {
        kh_lock_finish(request, KHCancelled);
        return;
    }
    self.chinese = zh;
    self.request = request;
    NSString *reason = enabled ? (zh ? @"开启 KiteHop 应用锁" : @"Turn on the KiteHop app lock")
                               : (zh ? @"关闭 KiteHop 应用锁" : @"Turn off the KiteHop app lock");
    [self authenticate:reason];
}

- (void)stop {
    if (!self.identity) return;
    uintptr_t identity = self.identity;
    self.identity = 0;
    [NSNotificationCenter.defaultCenter removeObserver:self];
    [NSWorkspace.sharedWorkspace.notificationCenter removeObserver:self];
    [NSDistributedNotificationCenter.defaultCenter removeObserver:self];
    [self cancel];
    if (self.selection) [self cancelSheet];
    kh_lock_state(identity, true, true);
}

// Ordinary app switching, permission sheets and occlusion are not hiding.
- (void)event:(NSNotification *)note {
    if (!NSThread.isMainThread) {
        dispatch_async(dispatch_get_main_queue(), ^{ [self event:note]; });
        return;
    }
    if (!self.identity) return;
    NSString *name = note.name;
    if ([name isEqual:NSWindowWillCloseNotification] || [name isEqual:NSApplicationWillTerminateNotification]) {
        [self stop];
        return;
    }
    if ([name isEqual:NSWorkspaceDidActivateApplicationNotification]) {
        NSRunningApplication *next = note.userInfo[NSWorkspaceApplicationKey];
        if (self.attempt && next && next.activationPolicy == NSApplicationActivationPolicyRegular &&
            next.processIdentifier != NSRunningApplication.currentApplication.processIdentifier) [self cancel];
        return;
    }
    if ([name isEqual:NSWindowWillBeginSheetNotification]) {
        // Includes an open panel whose WebKit request was already queued.
        if (self.content) dispatch_async(dispatch_get_main_queue(), ^{
            if (self.identity && self.content && [self.owner.attachedSheet isKindOfClass:NSSavePanel.class])
                [self cancelSheet];
        });
        return;
    }
    if ([name isEqual:NSWindowWillMiniaturizeNotification]) {
        self.miniaturizing = YES;
        if (self.locked && self.attempt) self.automatic = YES;
        [self cancel];
        if (self.enabled) [self shield:YES];
        return;
    }
    if ([name isEqual:NSWindowDidDeminiaturizeNotification]) {
        self.miniaturizing = NO;
        if (self.content) [self shield:self.locked];
    }
    if ([name isEqual:@"com.apple.screenIsLocked"]) self.screenLocked = YES;
    if ([name isEqual:@"com.apple.screenIsUnlocked"]) self.screenLocked = NO;
    if ([name isEqual:NSWorkspaceSessionDidResignActiveNotification]) self.sessionInactive = YES;
    if ([name isEqual:NSWorkspaceSessionDidBecomeActiveNotification]) self.sessionInactive = NO;
    if ([name isEqual:NSWorkspaceWillSleepNotification]) self.sleeping = YES;
    if ([name isEqual:NSWorkspaceDidWakeNotification]) self.sleeping = NO;
    if (self.screenLocked || self.sessionInactive || self.sleeping || [name isEqual:NSApplicationWillHideNotification]) {
        [self protect];
        return;
    }
    // Let AppKit finish ordering the window and returning keyboard focus.
    dispatch_async(dispatch_get_main_queue(), ^{ [self showIfNeeded]; });
}

- (void)observe {
    NSNotificationCenter *center = NSNotificationCenter.defaultCenter;
    for (NSString *name in @[NSApplicationWillHideNotification, NSApplicationDidUnhideNotification,
                             NSApplicationDidBecomeActiveNotification, NSApplicationWillTerminateNotification]) {
        [center addObserver:self selector:@selector(event:) name:name object:nil];
    }
    for (NSString *name in @[NSWindowDidBecomeKeyNotification, NSWindowWillBeginSheetNotification,
                             NSWindowDidEndSheetNotification, NSWindowWillCloseNotification,
                             NSWindowWillMiniaturizeNotification, NSWindowDidDeminiaturizeNotification]) {
        [center addObserver:self selector:@selector(event:) name:name object:self.owner];
    }
    for (NSString *name in @[NSWorkspaceSessionDidResignActiveNotification, NSWorkspaceSessionDidBecomeActiveNotification,
                             NSWorkspaceWillSleepNotification, NSWorkspaceDidWakeNotification,
                             NSWorkspaceDidActivateApplicationNotification]) {
        [NSWorkspace.sharedWorkspace.notificationCenter addObserver:self selector:@selector(event:) name:name object:nil];
    }
    for (NSString *name in @[@"com.apple.screenIsLocked", @"com.apple.screenIsUnlocked"]) {
        [NSDistributedNotificationCenter.defaultCenter addObserver:self selector:@selector(event:) name:name object:nil
                                                suspensionBehavior:NSNotificationSuspensionBehaviorDeliverImmediately];
    }
}
@end

static char guardKey;

void kh_lock_save(void *owner, const char *name, uintptr_t token) {
    KHAppLock *guard = objc_getAssociatedObject((__bridge NSWindow *)owner, &guardKey);
    if (!guard) { kh_lock_selection(token, NULL); return; }
    [guard choose:name ? [NSString stringWithUTF8String:name] : nil token:token];
}

bool kh_lock_install(void *owner, uintptr_t identity, bool enabled, bool zh) {
    NSWindow *window = (__bridge NSWindow *)owner;
    if (!window.contentView || objc_getAssociatedObject(window, &guardKey)) return false;
    KHAppLock *guard = [KHAppLock new];
    guard.owner = window;
    guard.identity = identity;
    guard.chinese = zh;
    guard.enabled = enabled;
    objc_setAssociatedObject(window, &guardKey, guard, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
    [guard observe];
    if (enabled) [guard protect];
    return true;
}

void kh_lock_change(void *owner, uintptr_t request, bool enabled, bool zh) {
    KHAppLock *guard = objc_getAssociatedObject((__bridge NSWindow *)owner, &guardKey);
    if (!guard) { kh_lock_finish(request, KHUnavailable); return; }
    [guard change:enabled request:request chinese:zh];
}

void kh_lock_cancel(void *owner, uintptr_t request) {
    KHAppLock *guard = objc_getAssociatedObject((__bridge NSWindow *)owner, &guardKey);
    if (guard.request == request) [guard cancel];
}

void kh_lock_language(void *owner, bool zh) {
    KHAppLock *guard = objc_getAssociatedObject((__bridge NSWindow *)owner, &guardKey);
    guard.chinese = zh;
    if (guard.content) [guard shield:YES];
}
