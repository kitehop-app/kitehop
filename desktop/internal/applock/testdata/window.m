#import "../window_darwin.m"
#import <WebKit/WebKit.h>
#include <assert.h>

static BOOL locked, closed, writable;
static uintptr_t last;
static int outcome;
static uintptr_t lastSelection;
static BOOL replied[64];
static BOOL acceptedPath;

void kh_lock_selection(uintptr_t token, char *path) {
    assert(token < 64 && !replied[token]);
    replied[token] = YES;
    lastSelection = token;
    acceptedPath = path != NULL;
}

void kh_lock_state(uintptr_t id, bool blocked, bool retired) {
    assert(id == 11 && !closed);
    locked = blocked;
    closed = retired;
}

bool kh_lock_finish(uintptr_t id, int result) {
    last = id;
    outcome = result;
    return writable && result == KHAccepted;
}

@interface Attempt : NSObject
@property BOOL cancelled;
@end
@implementation Attempt
- (void)invalidate { self.cancelled = YES; }
@end

@interface OtherApp : NSObject
@end
@implementation OtherApp
- (NSApplicationActivationPolicy)activationPolicy { return NSApplicationActivationPolicyRegular; }
- (pid_t)processIdentifier { return -1; }
@end

@interface TestWindow : NSWindow
@property (strong) NSWindow *testSheet;
@end
@implementation TestWindow
- (NSWindow *)attachedSheet { return self.testSheet; }
- (void)endSheet:(NSWindow *)sheet returnCode:(NSModalResponse)code {
    assert(sheet == self.testSheet && code == NSModalResponseCancel);
    self.testSheet = nil;
}
@end

@interface Save : NSWindow
@property BOOL canCreateDirectories;
@property BOOL deferred, cancelled;
@property (copy) NSString *nameFieldStringValue;
@property (copy) void (^reply)(NSModalResponse);
@end
@implementation Save
- (void)beginSheetModalForWindow:(TestWindow *)window completionHandler:(void (^)(NSModalResponse))reply {
    if (!self.deferred) window.testSheet = self;
    self.reply = reply;
}
- (void)cancel:(id)sender {
    self.cancelled = YES;
    if (self.reply) self.reply(NSModalResponseCancel);
}
- (NSURL *)URL { return [NSURL fileURLWithPath:@"/fixture"]; }
@end

@interface Fixture : KHAppLock
@property int prompts;
@property BOOL front;
@property (strong) Save *panel;
@property (copy) void (^onCreate)(Fixture *);
@property BOOL deferred;
@end
@implementation Fixture
- (NSSavePanel *)savePanel {
    self.panel = [Save new];
    self.panel.deferred = self.deferred;
    void (^hook)(Fixture *) = self.onCreate;
    self.onCreate = nil;
    if (hook) hook(self);
    return (NSSavePanel *)(id)self.panel;
}
- (BOOL)presented { return !self.miniaturizing && !self.screenLocked && !self.sessionInactive && !self.sleeping; }
- (BOOL)ready { return self.identity && self.front && [self presented] && !self.owner.attachedSheet; }
- (void)authenticate:(NSString *)reason {
    assert(reason.length > 0);
    self.prompts++;
    self.attempt = (LAContext *)(id)[Attempt new];
}
- (void)receive:(NSString *)name {
    [self event:[NSNotification notificationWithName:name object:self.owner]];
    [self showIfNeeded];
}
@end

int main(void) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        TestWindow *window = [[TestWindow alloc] initWithContentRect:NSMakeRect(0, 0, 650, 490)
            styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable
            backing:NSBackingStoreBuffered defer:YES];
        window.releasedWhenClosed = NO;
        NSView *original = window.contentView;
        WKWebViewConfiguration *config = [WKWebViewConfiguration new];
        config.websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore;
        WKWebView *web = [[WKWebView alloc] initWithFrame:original.bounds configuration:config];
        [original addSubview:web];
        NSTextField *draft = [NSTextField textFieldWithString:@"unsent"];
        [original addSubview:draft];
        [window makeFirstResponder:web];
        assert(!window.visible);
        Fixture *gate = [Fixture new];
        gate.identity = 11;
        gate.owner = window;
        gate.enabled = YES;
        [gate protect];
        [gate showIfNeeded];
        assert(locked && window.contentView == gate.cover && !draft.window && !gate.attempt);
        assert(!web.window && window.firstResponder != web && [window.contentView hitTest:NSMakePoint(50,50)] != web);
        [gate choose:@"fixture" token:20];
        assert(!gate.panel && !acceptedPath && lastSelection == 20);
        gate.front = YES;
        [gate receive:NSWindowDidBecomeKeyNotification];
        [gate receive:NSApplicationDidBecomeActiveNotification];
        assert(gate.attempt && gate.prompts == 1);
        [gate finish:gate.attempt result:KHCancelled];
        [gate receive:NSApplicationDidBecomeActiveNotification];
        assert(locked && gate.prompts == 1 && gate.retry.enabled && !draft.window);
        [gate retryUnlock:nil];
        Attempt *old = (Attempt *)(id)gate.attempt;
        gate.front = NO;
        [gate receive:NSApplicationWillHideNotification];
        assert(old.cancelled && !gate.attempt);
        gate.front = YES;
        [gate receive:NSApplicationDidUnhideNotification];
        [gate finish:(LAContext *)(id)old result:KHAccepted];
        assert(locked && !draft.window && gate.prompts == 3);
        gate.front = NO;
        [gate finish:gate.attempt result:KHAccepted];
        assert(locked && gate.returnBy && !draft.window);
        gate.front = YES;
        [gate receive:NSWindowDidBecomeKeyNotification];
        assert(!locked && window.contentView == original && draft.window == window && web.window == window);
        assert([draft.stringValue isEqual:@"unsent"]);
        [gate receive:NSApplicationDidResignActiveNotification];
        [gate receive:NSApplicationDidBecomeActiveNotification];
        assert(!locked && gate.prompts == 3);
        [gate receive:NSWindowWillMiniaturizeNotification];
        assert(!locked && !draft.window);
        [gate receive:NSWindowDidDeminiaturizeNotification];
        assert(!locked && draft.window == window && gate.prompts == 3);
        [gate receive:NSWindowWillMiniaturizeNotification];
        window.testSheet = [Save new];
        [gate receive:@"com.apple.screenIsLocked"];
        [gate receive:NSWindowDidDeminiaturizeNotification];
        assert(!window.attachedSheet && window.firstResponder == gate.retry);
        assert(locked && !draft.window && !gate.attempt);
        [gate receive:@"com.apple.screenIsUnlocked"];
        assert(locked && gate.prompts == 4);
        [gate finish:gate.attempt result:KHUnavailable];
        assert(locked && !draft.window);
        [gate change:NO request:1 chinese:YES];
        assert(last == 1 && outcome == KHCancelled && gate.enabled);
        [gate retryUnlock:nil];
        [gate finish:gate.attempt result:KHAccepted];
        [gate change:NO request:9 chinese:NO];
        gate.front = NO;
        [gate finish:gate.attempt result:KHUnavailable];
        assert(last == 9 && outcome == KHUnavailable && gate.enabled);
        gate.front = YES;
        [gate choose:@"fixture" token:21];
        Save *oldPanel = gate.panel;
        [gate protect];
        assert(!window.attachedSheet && lastSelection == 21 && !acceptedPath);
        [gate showIfNeeded];
        [gate finish:gate.attempt result:KHAccepted];
        [gate choose:@"fixture" token:22];
        assert(window.attachedSheet && gate.selection == 22);
        oldPanel.reply(NSModalResponseOK);
        assert(!acceptedPath && gate.selection == 22);
        window.testSheet = nil;
        gate.panel.reply(NSModalResponseOK);
        assert(lastSelection == 22 && acceptedPath && !gate.selection);
        gate.onCreate = ^(Fixture *current) {
            [current choose:@"second" token:24];
            assert(lastSelection == 24 && !acceptedPath && current.selection == 23);
        };
        [gate choose:@"first" token:23];
        assert(window.attachedSheet && gate.selection == 23);
        [gate cancelSheet];
        assert(lastSelection == 23 && !acceptedPath && !window.attachedSheet);
        gate.deferred = YES;
        [gate choose:@"deferred" token:25];
        assert(gate.selection == 25 && !window.attachedSheet);
        [gate receive:NSWindowWillMiniaturizeNotification];
        assert(lastSelection == 25 && !acceptedPath && gate.panel.cancelled && !gate.pendingPanel);
        [gate receive:NSWindowDidDeminiaturizeNotification];
        gate.panel.reply(NSModalResponseOK);
        assert(!acceptedPath && !window.attachedSheet);
        gate.deferred = NO;
        objc_setAssociatedObject(window, &guardKey, gate, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
        kh_lock_save((__bridge void *)window, "\xff", 26);
        assert(lastSelection == 26 && !acceptedPath && !gate.selection);
        kh_lock_save((__bridge void *)window, NULL, 27);
        assert(lastSelection == 27 && !acceptedPath && !gate.selection);
        gate.onCreate = ^(Fixture *current) { [current protect]; };
        [gate choose:@"interrupted" token:28];
        assert(lastSelection == 28 && !acceptedPath && !window.attachedSheet && !gate.selection);
        [gate showIfNeeded];
        [gate finish:gate.attempt result:KHAccepted];
        [gate change:NO request:2 chinese:YES];
        [gate change:NO request:3 chinese:YES];
        assert(last == 3 && outcome == KHBusy);
        [gate finish:gate.attempt result:KHAccepted];
        assert(last == 2 && outcome == KHAccepted && gate.enabled); // storage failed
        writable = YES;
        [gate change:NO request:4 chinese:YES];
        gate.front = NO;
        [gate finish:gate.attempt result:KHAccepted];
        assert(gate.enabled && gate.returnBy && last == 2);
        gate.front = YES;
        [gate receive:NSApplicationDidBecomeActiveNotification];
        assert(!gate.enabled && last == 4);
        [gate change:YES request:5 chinese:NO];
        LAContext *retired = gate.attempt;
        [gate receive:NSApplicationWillHideNotification];
        [gate finish:retired result:KHAccepted];
        assert(last == 5 && outcome == KHCancelled && !gate.enabled && !locked);
        [gate change:YES request:6 chinese:NO];
        [gate finish:gate.attempt result:KHAccepted];
        assert(gate.enabled && !locked);
        [gate change:NO request:7 chinese:NO];
        gate.front = NO;
        [gate finish:gate.attempt result:KHAccepted];
        assert(gate.returnBy && last == 6);
        [gate event:[NSNotification notificationWithName:NSWorkspaceDidActivateApplicationNotification
                    object:nil userInfo:@{NSWorkspaceApplicationKey:[OtherApp new]}]];
        gate.front = YES;
        [gate receive:NSApplicationDidBecomeActiveNotification];
        assert(last == 7 && outcome == KHCancelled && gate.enabled);
        [gate change:NO request:8 chinese:NO];
        gate.front = NO;
        [gate finish:gate.attempt result:KHAccepted];
        gate.returnBy = NSProcessInfo.processInfo.systemUptime - 1;
        gate.front = YES;
        [gate receive:NSWindowDidBecomeKeyNotification];
        assert(last == 8 && outcome == KHCancelled && gate.enabled);
        [gate receive:NSWorkspaceSessionDidResignActiveNotification];
        [gate receive:NSWorkspaceWillSleepNotification];
        gate.front = YES;
        [gate receive:NSWorkspaceDidWakeNotification];
        assert(locked && !gate.attempt && !draft.window);
        [gate receive:NSWorkspaceSessionDidBecomeActiveNotification];
        LAContext *late = gate.attempt;
        assert(late);
        [gate receive:NSWindowWillCloseNotification];
        [gate finish:late result:KHAccepted];
        assert(closed && locked && !draft.window && !window.visible);
        closed = NO;
        Fixture *retiring = [Fixture new];
        retiring.identity = 11;
        retiring.owner = window;
        retiring.front = YES;
        retiring.onCreate = ^(Fixture *current) { [current stop]; };
        [retiring choose:@"closed" token:29];
        assert(closed && lastSelection == 29 && !acceptedPath && !window.attachedSheet && !retiring.selection);
        [retiring choose:@"closed" token:30];
        assert(lastSelection == 30 && !acceptedPath && !window.attachedSheet);
        [window close];
    }
    return 0;
}
