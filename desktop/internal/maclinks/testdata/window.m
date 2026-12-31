#import "../window_darwin.m"
#include <assert.h>

// Pretend the synthetic owner is ordered in. No window or browser opens.
@interface Owner : NSWindow
@property BOOL temporarilyHidden;
@end
@implementation Owner
- (BOOL)isVisible { return !self.temporarilyHidden; }
@end

@interface Fixture : KHLinkPage
@property int loads;
@property BOOL blocked;
@end
@implementation Fixture
- (void)navigate:(NSURLRequest *)request {
    self.loads++;
    [super navigate:request];
}
- (void)webView:(WKWebView *)page decidePolicyForNavigationAction:(WKNavigationAction *)action
        decisionHandler:(void (^)(WKNavigationActionPolicy))decide {
    [super webView:page decidePolicyForNavigationAction:action decisionHandler:^(WKNavigationActionPolicy policy) {
        if ([action.request.URL.scheme isEqual:@"kitehop-test"]) self.blocked = policy == WKNavigationActionPolicyCancel;
        decide(policy);
    }];
}
@end

static void waitUntil(BOOL (^ready)(void), int line) {
    NSDate *end = [NSDate dateWithTimeIntervalSinceNow:8];
    while (!ready()) {
        if (end.timeIntervalSinceNow <= 0) {
            fprintf(stderr, "timed out at line %d\n", line);
            exit(1);
        }
        [NSRunLoop.currentRunLoop runUntilDate:[NSDate dateWithTimeIntervalSinceNow:0.01]];
    }
}

#define WAIT(condition) waitUntil(^BOOL{ return (condition); }, __LINE__)

static void evaluate(WKWebView *page, NSString *script) {
    __block BOOL finished = NO;
    [page evaluateJavaScript:script completionHandler:^(id result, NSError *error) {
        assert(!error && [result boolValue]);
        finished = YES;
    }];
    WAIT(finished);
}

static NSDictionary *update(NSWindow *owner, NSArray *ids, NSString *key, NSString *url, NSString *action) {
    NSDictionary *request = @{@"active":key, @"pages":ids, @"url":url, @"action":action,
                              @"bounds":@[@0.5, @0.125, @0.5, @0.625]};
    NSData *json = [NSJSONSerialization dataWithJSONObject:request options:0 error:nil];
    NSString *payload = [[NSString alloc] initWithData:json encoding:NSUTF8StringEncoding];
    char *raw = kh_link_sync((__bridge void *)owner, payload.UTF8String);
    if (!raw) return nil;
    NSData *result = [NSData dataWithBytes:raw length:strlen(raw)];
    free(raw);
    NSDictionary *status = [NSJSONSerialization JSONObjectWithData:result options:0 error:nil];
    if (key.length && status.count) {
        // boolValue would also accept 0 and 1, but Go's JSON decoder won't.
        for (NSString *field in @[@"back", @"forward", @"loading", @"close"]) {
            assert(status[field] && CFGetTypeID((__bridge CFTypeRef)status[field]) == CFBooleanGetTypeID());
        }
    }
    return status;
}

static KHLinkPanel *panel(NSWindow *owner) { return objc_getAssociatedObject(owner, &linkKey); }

int main(int argc, char **argv) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        Owner *owner = [[Owner alloc] initWithContentRect:NSMakeRect(0, 0, 1000, 720)
                                       styleMask:NSWindowStyleMaskTitled backing:NSBackingStoreBuffered defer:YES];
        owner.releasedWhenClosed = NO;
        NSView *content = owner.contentView;
        WKWebViewConfiguration *config = [WKWebViewConfiguration new];
        config.websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore;
        WKWebView *host = [[WKWebView alloc] initWithFrame:NSMakeRect(20, 30, 960, 640) configuration:config];
        host.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
        [content addSubview:host];
        [owner makeFirstResponder:host];
        NSResponder *initialFocus = owner.firstResponder;
        void *handle = (__bridge void *)owner;
        NSString *origin = [NSString stringWithUTF8String:argv[1]];
        NSString *start = [origin stringByAppendingString:@"/start"];
        NSArray *both = @[@"one", @"two"];
        assert(!kh_link_external(handle, "\xff"));
        assert(!kh_link_external(handle, "file:///anything"));
        assert(!kh_link_external(handle, "https://name@example.invalid/"));
        assert(!kh_link_sync(handle, "{\"active\":null}"));
        assert(!kh_link_sync(handle, "{\"active\":\"one\",\"pages\":[\"one\"],\"bounds\":null}"));
        assert(!update(owner, both, @"one", @"javascript:void(0)", @""));
        assert(!update(owner, both, @"other", start, @""));
        char *initial = kh_link_sync(handle, argv[2]);
        assert(initial);
        free(initial);
        KHLinkPage *page = panel(owner).active;
        WAIT([page.title isEqual:@"First"] && !page.loading);
        assert(owner.firstResponder == initialFocus);
        NSMenu *menu = [NSMenu new];
        NSEvent *click = [NSEvent mouseEventWithType:NSEventTypeRightMouseDown location:NSMakePoint(550, 220)
             modifierFlags:0 timestamp:0 windowNumber:owner.windowNumber context:nil eventNumber:1 clickCount:1 pressure:1];
        [page willOpenMenu:menu withEvent:click];
        assert(menu.numberOfItems == 1 && menu.itemArray[0].target == page && menu.itemArray[0].action == @selector(copy:));
        assert(page.window == owner && page.superview == content && content.subviews.lastObject == page);
        assert(NSEqualRects(page.frame, NSMakeRect(500, 190, 480, 400)));
        assert([[content hitTest:NSMakePoint(550, 200)] isDescendantOf:page]);
        assert([[content hitTest:NSMakePoint(490, 200)] isDescendantOf:host]);
        assert([[content hitTest:NSMakePoint(550, 600)] isDescendantOf:host]);
        [owner setContentSize:NSMakeSize(840, 560)];
        [NSNotificationCenter.defaultCenter postNotificationName:NSWindowDidResizeNotification object:owner];
        assert(NSEqualRects(page.frame, NSMakeRect(420, 150, 400, 300)));
        assert(!page.configuration.websiteDataStore.persistent);
        assert(!page.configuration.userContentController.userScripts.count);
        assert(page.configuration.websiteDataStore != host.configuration.websiteDataStore);
        NSDictionary *status = update(owner, both, @"one", start, @"");
        assert([status[@"url"] hasSuffix:@"/first"] && ![status[@"back"] boolValue]);
        evaluate(page, @"typeof window.wails === 'undefined' && document.cookie === 'fixture=1'");
        evaluate(page, @"document.getElementById('next').click(); true");
        WAIT([page.title isEqual:@"Second"] && !page.loading);
        char *secondStatus = kh_link_sync(handle, argv[2]);
        assert(secondStatus);
        puts(secondStatus);
        free(secondStatus);
        assert(update(owner, both, @"two", start, @""));
        KHLinkPage *second = panel(owner).active;
        assert(second.superview == content && !page.superview);
        assert(second.configuration.websiteDataStore != page.configuration.websiteDataStore);
        WAIT([second.title isEqual:@"First"] && !second.loading);
        assert(update(owner, both, @"", @"", @""));
        assert(!page.superview && !second.superview && panel(owner).pages.count == 2);
        status = update(owner, both, @"one", start, @"");
        assert(page.superview == content && [status[@"url"] hasSuffix:@"/second"] && [status[@"back"] boolValue]);
        update(owner, @[@"one"], @"one", start, @"back");
        assert(!second.navigationDelegate && !second.UIDelegate && !panel(owner).pages[@"two"]);
        WAIT([page.title isEqual:@"First"] && !page.loading);
        assert([page.status[@"forward"] boolValue]);
        update(owner, both, @"one", start, @"forward");
        WAIT([page.title isEqual:@"Second"] && !page.loading);
        evaluate(page, @"history.pushState(null, '', '/?q=50%ZZ'); true");
        WAIT([page.location.absoluteString containsString:@"50%"]);
        assert([page.status[@"url"] hasPrefix:origin]);
        evaluate(page, @"document.getElementById('file').click(); true");
        WAIT([page.failure isEqual:@"download"]);
        assert(!page.superview && [page.location.path isEqual:@"/attachment"]);
        assert(![page.status[@"loading"] boolValue]);
        status = update(owner, both, @"one", start, @"back");
        assert(page.superview && ![status[@"error"] length]);
        NSEvent *close = [NSEvent keyEventWithType:NSEventTypeKeyDown location:NSZeroPoint
                modifierFlags:NSEventModifierFlagCommand | NSEventModifierFlagCapsLock timestamp:0 windowNumber:owner.windowNumber
                context:nil characters:@"w" charactersIgnoringModifiers:@"w" isARepeat:NO keyCode:13];
        [owner makeFirstResponder:host];
        [owner performKeyEquivalent:close];
        assert(!page.closeRequested);
        [owner makeFirstResponder:page];
        assert([owner performKeyEquivalent:close]);
        assert([update(owner, both, @"one", start, @"")[@"close"] boolValue]);
        assert(owner.firstResponder == host);
        assert(![update(owner, both, @"one", start, @"")[@"close"] boolValue]);

        [NSNotificationCenter.defaultCenter postNotificationName:NSWindowWillMiniaturizeNotification object:owner];
        [owner orderOut:nil];
        owner.temporarilyHidden = YES;
        assert(update(owner, both, @"one", start, @""));
        assert(!page.superview && panel(owner).pages.count == 1);
        owner.temporarilyHidden = NO;
        assert(update(owner, both, @"one", start, @"") && page.superview);
        owner.contentView = [NSView new];
        assert(!page.window && page.hidden);
        status = update(owner, both, @"one", start, @"");
        assert(status && !status.count);
        assert(!page.superview && !owner.contentView.subviews.count);
        owner.contentView = content;
        assert(update(owner, both, @"one", start, @"") && !page.hidden);
        [host removeFromSuperview];
        host = [[WKWebView alloc] initWithFrame:content.bounds configuration:config];
        [content addSubview:host];
        assert(update(owner, both, @"one", start, @""));
        assert(panel(owner).host == host && panel(owner).active != page && !page.navigationDelegate);
        page = panel(owner).active;
        [NSNotificationCenter.defaultCenter postNotificationName:NSApplicationWillHideNotification object:NSApp];
        assert(!page.navigationDelegate && !panel(owner));

        assert(update(owner, both, @"one", [origin stringByAppendingString:@"/empty"], @""));
        page = panel(owner).active;
        WAIT(!page.loading);
        assert([update(owner, both, @"one", start, @"")[@"error"] isEqual:@"failed"]);
        assert(!page.superview);
        update(owner, @[], @"", @"", @"");
        assert(!panel(owner));
        assert(update(owner, both, @"one", [origin stringByAppendingString:@"/hold"], @""));
        page = panel(owner).active;
        assert(page.loading);
        WKNavigation *old = page.pending;
        [page navigate:[NSURLRequest requestWithURL:[NSURL URLWithString:[origin stringByAppendingString:@"/hold?two"]]]];
        WKNavigation *current = page.pending;
        assert(current && old && current != old);
        status = update(owner, both, @"one", start, @"stop");
        assert([status[@"error"] isEqual:@"failed"] && ![status[@"loading"] boolValue]);
        [page webView:page didStartProvisionalNavigation:old];
        [page webView:page didCommitNavigation:old];
        assert(page.pending == current && page.stopPending && [page.failure isEqual:@"failed"]);
        WAIT(!page.loading);
        assert(!page.superview && [page.failure isEqual:@"failed"]);
        update(owner, @[], @"", @"", @"");

        assert(update(owner, both, @"one", start, @""));
        page = panel(owner).active;
        WAIT([page.title isEqual:@"First"] && !page.loading);
        [page webViewWebContentProcessDidTerminate:page];
        assert(![page.status[@"back"] boolValue] && !page.superview);
        update(owner, both, @"one", start, @"reload");
        WAIT(page.hasDocument && !page.loading);
        evaluate(page, @"document.getElementById('next').click(); true");
        WAIT([page.title isEqual:@"Second"] && !page.loading);
        [page webViewWebContentProcessDidTerminate:page];
        assert([page.status[@"back"] boolValue] && !page.superview);
        status = update(owner, both, @"one", start, @"back");
        assert(![status[@"error"] length] && [status[@"loading"] boolValue]);
        WAIT([page.title isEqual:@"First"] && !page.loading);
        update(owner, both, @"one", start, @"");
        assert(page.superview == content && !page.failure);
        [page navigate:[NSURLRequest requestWithURL:[NSURL URLWithString:[origin stringByAppendingString:@"/loop"]]]];
        WAIT(page.failure && !page.loading);
        assert(!page.superview && [page.failure isEqual:@"failed"]);
        update(owner, both, @"one", start, @"back");
        assert(page.superview == content && [page.location.path isEqual:@"/first"]);

        Fixture *guard = [[Fixture alloc] initWithURL:[NSURL URLWithString:[origin stringByAppendingString:@"/second"]]];
        panel(owner).pages[@"two"] = guard;
        update(owner, both, @"two", start, @"");
        WAIT([guard.title isEqual:@"Second"] && !guard.loading);
        evaluate(guard, @"document.getElementById('blocked').click(); true");
        WAIT(guard.blocked);
        int before = guard.loads;
        evaluate(guard, @"let a=document.createElement('a'); a.href='/out?port='+location.port; a.click(); true");
        WAIT([guard.title isEqual:@"Form"] && !guard.loading);
        assert(guard.loads == before + 1 && [guard.location.host isEqual:@"localhost"]);
        evaluate(guard, @"let f=document.forms[0]; f.action='http://127.0.0.1:'+location.port+'/sent'; f.submit(); true");
        WAIT([guard.title isEqual:@"Sent"] && !guard.loading);
        assert(guard.loads == before + 2 && [guard.location.host isEqual:@"127.0.0.1"]);
        [panel(owner) retire:[NSNotification notificationWithName:@"com.apple.screenIsLocked" object:nil]];
        assert(!panel(owner) && !guard.superview && !page.navigationDelegate && !guard.navigationDelegate);
        for (NSString *name in @[NSWorkspaceSessionDidResignActiveNotification, NSWorkspaceWillSleepNotification, NSWorkspaceWillPowerOffNotification]) {
            update(owner, both, @"one", start, @"");
            [NSWorkspace.sharedWorkspace.notificationCenter postNotificationName:name object:nil];
            assert(!panel(owner));
        }
        for (int covered = 0; covered < 2; covered++) {
            assert(update(owner, both, @"one", start, @""));
            KHLinkPage *first = panel(owner).active;
            assert(update(owner, both, @"two", start, @""));
            KHLinkPage *second = panel(owner).active;
            if (covered) owner.contentView = [NSView new];
            else owner.temporarilyHidden = YES;
            assert(update(owner, @[@"two"], @"", @"", @""));
            assert(!first.navigationDelegate && second.navigationDelegate && panel(owner).pages.count == 1);
            assert(update(owner, @[], @"", @"", @""));
            assert(!panel(owner) && !second.navigationDelegate);
            if (covered) owner.contentView = content;
            else owner.temporarilyHidden = NO;
        }
        assert(update(owner, both, @"one", start, @""));
        KHLinkPage *orphan = panel(owner).active;
        [host removeFromSuperview];
        panel(owner).host = nil; // Simulate a released weak host.
        assert(!update(owner, both, @"one", start, @""));
        assert(!panel(owner) && !orphan.navigationDelegate);
        [content addSubview:host];
        assert(update(owner, both, @"one", start, @""));
        [owner close];
        assert(!panel(owner));
    }
}
