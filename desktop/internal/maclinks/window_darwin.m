//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#import <objc/runtime.h>

static BOOL webURL(NSURL *url) {
    NSString *scheme = url.scheme.lowercaseString;
    return ([scheme isEqual:@"https"] || [scheme isEqual:@"http"]) &&
           url.host.length && !url.user && !url.password;
}

static WKWebView *hostView(NSWindow *owner);

// The host owns the trusted toolbar. No scripts, URL handlers or website
// data stores from its web view are shared with a preview.
@interface KHLinkPage : WKWebView <WKNavigationDelegate, WKUIDelegate>
@property (strong) NSURL *requested, *failedURL;
@property (strong) WKNavigation *pending;
@property (copy) NSString *failure;
@property BOOL stopPending, hasDocument, closeRequested;
@end

@implementation KHLinkPage
- (instancetype)initWithURL:(NSURL *)url {
    WKWebViewConfiguration *configuration = [WKWebViewConfiguration new];
    configuration.websiteDataStore = WKWebsiteDataStore.nonPersistentDataStore;
    configuration.preferences.javaScriptCanOpenWindowsAutomatically = NO;
    configuration.mediaTypesRequiringUserActionForPlayback = WKAudiovisualMediaTypeAll;
    self = [super initWithFrame:NSZeroRect configuration:configuration];
    if (!self) return nil;
    self.navigationDelegate = self;
    self.UIDelegate = self;
    self.allowsBackForwardNavigationGestures = YES;
    self.allowsLinkPreview = NO;
    [self navigate:[NSURLRequest requestWithURL:url]];
    return self;
}

- (void)willOpenMenu:(NSMenu *)menu withEvent:(NSEvent *)event {
    // Keep Copy, without WebKit's file and new-window actions.
    [menu removeAllItems];
    BOOL chinese = [NSLocale.preferredLanguages.firstObject hasPrefix:@"zh"];
    NSMenuItem *copy = [menu addItemWithTitle:chinese ? @"复制" : @"Copy" action:@selector(copy:) keyEquivalent:@""];
    copy.target = self;
}

- (BOOL)ownsFocus {
    NSResponder *focus = self.window.firstResponder;
    return [focus isKindOfClass:NSView.class] && [(NSView *)focus isDescendantOf:self];
}

- (void)viewDidMoveToWindow {
    [super viewDidMoveToWindow];
    // During minimization the app can temporarily swap out the entire
    // content view without locking. Only a fresh layout may reveal it again.
    if (!self.window && self.superview) {
        self.hidden = YES;
        if (@available(macOS 12.0, *)) [self pauseAllMediaPlaybackWithCompletionHandler:nil];
    }
}

- (void)detach {
    if (!self.superview) return;
    NSWindow *owner = self.window;
    WKWebView *host = self.ownsFocus ? hostView(owner) : nil;
    [self removeFromSuperview];
    if (host && host.window == owner && !host.hidden) [owner makeFirstResponder:host];
    if (@available(macOS 12.0, *)) [self pauseAllMediaPlaybackWithCompletionHandler:nil];
}

- (void)retire {
    self.navigationDelegate = nil;
    self.UIDelegate = nil;
    [self stopLoading];
    _pending = nil;
    [self detach];
}

- (NSURL *)location {
    // During provisional navigation the previous document can still be
    // visible. Report its committed URL until WebKit actually replaces it.
    NSURL *url = _failedURL ?: self.backForwardList.currentItem.URL ?: self.URL;
    return webURL(url) ? url : _requested;
}

- (void)fail:(NSURL *)url download:(BOOL)download {
    _failedURL = webURL(url) ? url : self.location;
    _failure = download ? @"download" : @"failed";
    [self detach];
}

- (void)clearFailure {
    _failure = nil;
    _failedURL = nil;
}

- (void)begin:(WKNavigation *)navigation {
    if (!navigation) return;
    // The toolbar stops polling on error. Retire that state as soon as
    // WebKit accepts a new navigation, before its asynchronous callbacks.
    [self clearFailure];
    _stopPending = NO;
    _pending = navigation;
}

- (void)navigate:(NSURLRequest *)request {
    _requested = request.URL;
    [self begin:[self loadRequest:request]];
}

- (void)act:(NSString *)action {
    if ([action isEqual:@"back"]) {
        // A rejected download or provisional load leaves the old page
        // intact. A failed document or a dead process does not.
        if (_failure && _hasDocument) [self clearFailure];
        else if (self.canGoBack) [self begin:[self goBack]];
    } else if ([action isEqual:@"forward"]) {
        if (self.canGoForward) [self begin:[self goForward]];
    } else if ([action isEqual:@"reload"]) {
        WKNavigation *navigation = _failedURL ? nil : [self reload];
        if (navigation) [self begin:navigation];
        else [self navigate:[NSURLRequest requestWithURL:self.location]];
    } else if ([action isEqual:@"stop"] && (self.loading || _pending)) {
        // WebKit may report loading before stopLoading can cancel the job.
        if (_pending) _stopPending = YES;
        else [self stopLoading];
        if (!_hasDocument) [self fail:_requested download:NO];
    }
}

- (NSDictionary *)status {
    // A 204 or cancelled first navigation may never commit a document.
    BOOL loading = !_failure && (self.loading || (!_hasDocument && _pending));
    if (!loading && !_hasDocument && !_failure) [self fail:_requested download:NO];
    // Boxing a logical expression directly would encode an integer in JSON.
    BOOL back = self.canGoBack || (_failure && _hasDocument);
    BOOL close = _closeRequested;
    _closeRequested = NO;
    return @{@"url":self.location.absoluteString, @"back":@(back),
             @"forward":@(self.canGoForward), @"loading":@(loading),
             @"error":_failure ?: @"", @"close":@(close)};
}

- (BOOL)performKeyEquivalent:(NSEvent *)event {
    NSEventModifierFlags modifiers = NSEventModifierFlagCommand | NSEventModifierFlagOption |
                                     NSEventModifierFlagShift | NSEventModifierFlagControl;
    if ((event.modifierFlags & modifiers) == NSEventModifierFlagCommand && self.ownsFocus) {
        NSString *key = event.charactersIgnoringModifiers.lowercaseString;
        if ([key isEqual:@"w"]) { _closeRequested = YES; return YES; }
        if ([key isEqual:@"["]) { [self act:@"back"]; return YES; }
        if ([key isEqual:@"]"]) { [self act:@"forward"]; return YES; }
        if ([key isEqual:@"r"]) { [self act:@"reload"]; return YES; }
    }
    return [super performKeyEquivalent:event];
}

- (void)webView:(WKWebView *)page decidePolicyForNavigationAction:(WKNavigationAction *)action
        decisionHandler:(void (^)(WKNavigationActionPolicy))decide {
    NSURL *url = action.request.URL;
    if (!webURL(url)) {
        decide(WKNavigationActionPolicyCancel);
        return;
    }
    if (@available(macOS 11.3, *)) {
        if (action.shouldPerformDownload) {
            decide(WKNavigationActionPolicyCancel);
            if (action.targetFrame.mainFrame || !action.targetFrame) [self fail:url download:YES];
            return;
        }
    }
    // Reissue clicks and GET forms once without an app-link gesture. Keep
    // target=_blank in this tab, reject popups, and preserve POST semantics.
    BOOL link = action.navigationType == WKNavigationTypeLinkActivated;
    BOOL fragment = url.fragment && [[url.absoluteString componentsSeparatedByString:@"#"].firstObject
                                      isEqual:[page.URL.absoluteString componentsSeparatedByString:@"#"].firstObject];
    BOOL get = [action.request.HTTPMethod isEqual:@"GET"];
    BOOL replay = get && ((link && (!fragment || !action.targetFrame)) || action.navigationType == WKNavigationTypeFormSubmitted);
    if (!action.targetFrame || (action.targetFrame.mainFrame && replay)) {
        decide(WKNavigationActionPolicyCancel);
        if (replay) [self navigate:action.request];
        return;
    }
    decide(WKNavigationActionPolicyAllow);
}

- (void)webView:(WKWebView *)page decidePolicyForNavigationResponse:(WKNavigationResponse *)response
        decisionHandler:(void (^)(WKNavigationResponsePolicy))decide {
    NSURLResponse *result = response.response;
    BOOL allowed = webURL(result.URL);
    BOOL download = !response.canShowMIMEType;
    if ([result isKindOfClass:NSHTTPURLResponse.class]) {
        NSString *disposition = [(NSHTTPURLResponse *)result valueForHTTPHeaderField:@"Content-Disposition"];
        download |= [[disposition.lowercaseString stringByTrimmingCharactersInSet:
                       NSCharacterSet.whitespaceCharacterSet] hasPrefix:@"attachment"];
    }
    decide(allowed && !download ? WKNavigationResponsePolicyAllow : WKNavigationResponsePolicyCancel);
    if (allowed && download && response.forMainFrame) [self fail:result.URL download:YES];
}

- (void)clearPending:(WKNavigation *)navigation {
    if (navigation != _pending) return;
    _pending = nil;
    _stopPending = NO;
}

- (void)webView:(WKWebView *)page didStartProvisionalNavigation:(WKNavigation *)navigation {
    if (_pending != navigation) return;
    BOOL stop = _stopPending;
    [self clearPending:navigation];
    if (stop) [page stopLoading];
}

- (void)webView:(WKWebView *)page didFinishNavigation:(WKNavigation *)navigation {
    [self clearPending:navigation];
}

- (void)webView:(WKWebView *)page didCommitNavigation:(WKNavigation *)navigation {
    if (_pending && _pending != navigation) return;
    [self clearPending:navigation];
    _hasDocument = YES;
    [self clearFailure];
}

- (void)navigation:(WKNavigation *)navigation failed:(NSError *)error committed:(BOOL)committed {
    if (_pending && _pending != navigation) return;
    [self clearPending:navigation];
    if (([error.domain isEqual:NSURLErrorDomain] && error.code == NSURLErrorCancelled) ||
        ([error.domain isEqual:@"WebKitErrorDomain"] && error.code == 102)) return;
    if (committed) _hasDocument = NO;
    [self fail:error.userInfo[NSURLErrorFailingURLErrorKey] download:NO];
}

- (void)webView:(WKWebView *)page didFailProvisionalNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    [self navigation:navigation failed:error committed:NO];
}

- (void)webView:(WKWebView *)page didFailNavigation:(WKNavigation *)navigation withError:(NSError *)error {
    [self navigation:navigation failed:error committed:YES];
}

- (void)webViewWebContentProcessDidTerminate:(WKWebView *)page {
    [self clearPending:_pending];
    _hasDocument = NO;
    [self fail:self.location download:NO];
}

- (void)webView:(WKWebView *)page didReceiveAuthenticationChallenge:(NSURLAuthenticationChallenge *)challenge
        completionHandler:(void (^)(NSURLSessionAuthChallengeDisposition, NSURLCredential *))reply {
    BOOL trust = [challenge.protectionSpace.authenticationMethod isEqual:NSURLAuthenticationMethodServerTrust];
    reply(trust ? NSURLSessionAuthChallengePerformDefaultHandling : NSURLSessionAuthChallengeCancelAuthenticationChallenge, nil);
}

- (void)webView:(WKWebView *)page runOpenPanelWithParameters:(WKOpenPanelParameters *)parameters
    initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(NSArray<NSURL *> *))reply {
    reply(nil);
}

- (void)webView:(WKWebView *)page requestMediaCapturePermissionForOrigin:(WKSecurityOrigin *)origin
    initiatedByFrame:(WKFrameInfo *)frame type:(WKMediaCaptureType)type decisionHandler:(void (^)(WKPermissionDecision))decide {
    decide(WKPermissionDecisionDeny);
}
@end

// One panel per trusted desktop window. Only the selected, healthy page
// belongs to the view hierarchy. Detached tabs retain their own history.
static char linkKey;

@interface KHLinkPanel : NSObject
@property (weak) NSWindow *owner;
@property (weak) WKWebView *host;
@property (strong) NSMutableDictionary<NSString *, KHLinkPage *> *pages;
@property (weak) KHLinkPage *active;
@property NSRect bounds;
@end

@implementation KHLinkPanel
- (instancetype)initWithHost:(WKWebView *)host {
    self = [super init];
    if (!self) return nil;
    _owner = host.window;
    _host = host;
    _pages = [NSMutableDictionary new];
    NSNotificationCenter *center = NSNotificationCenter.defaultCenter;
    [center addObserver:self selector:@selector(resize:) name:NSWindowDidResizeNotification object:_owner];
    [center addObserver:self selector:@selector(retire:) name:NSWindowWillCloseNotification object:_owner];
    [center addObserver:self selector:@selector(retire:) name:NSApplicationWillHideNotification object:nil];
    [center addObserver:self selector:@selector(retire:) name:NSApplicationWillTerminateNotification object:nil];
    for (NSString *name in @[NSWorkspaceSessionDidResignActiveNotification, NSWorkspaceWillSleepNotification, NSWorkspaceWillPowerOffNotification])
        [NSWorkspace.sharedWorkspace.notificationCenter addObserver:self selector:@selector(retire:) name:name object:nil];
    [NSDistributedNotificationCenter.defaultCenter addObserver:self selector:@selector(retire:) name:@"com.apple.screenIsLocked"
                            object:nil suspensionBehavior:NSNotificationSuspensionBehaviorDeliverImmediately];
    return self;
}

- (void)stopObserving {
    [NSNotificationCenter.defaultCenter removeObserver:self];
    [NSWorkspace.sharedWorkspace.notificationCenter removeObserver:self];
    [NSDistributedNotificationCenter.defaultCenter removeObserver:self];
}

- (void)dealloc { [self stopObserving]; }

- (void)retire:(NSNotification *)note {
    if (!NSThread.isMainThread) {
        dispatch_async(dispatch_get_main_queue(), ^{ [self retire:nil]; });
        return;
    }
    [self stopObserving];
    for (KHLinkPage *page in _pages.allValues) [page retire];
    [_pages removeAllObjects];
    if (objc_getAssociatedObject(_owner, &linkKey) == self)
        objc_setAssociatedObject(_owner, &linkKey, nil, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
}

- (NSRect)frame {
    NSView *content = _owner.contentView;
    if (!content || _host.window != _owner || _host.superview != content || _host.hidden) return NSZeroRect;
    NSRect view = [_host convertRect:_host.bounds toView:content];
    CGFloat top = content.flipped ? NSMinY(_bounds) : 1 - NSMaxY(_bounds);
    NSRect frame = NSMakeRect(NSMinX(view) + NSMinX(_bounds) * NSWidth(view),
                              NSMinY(view) + top * NSHeight(view),
                              NSWidth(_bounds) * NSWidth(view), NSHeight(_bounds) * NSHeight(view));
    return NSIntegralRectWithOptions(NSIntersectionRect(frame, content.bounds), NSAlignAllEdgesInward);
}

- (void)resize:(NSNotification *)note {
    KHLinkPage *page = _active;
    if (!page.superview) return;
    NSRect frame = self.frame;
    if (NSIsEmptyRect(frame)) [page detach];
    else page.frame = frame;
}

- (void)retainPages:(NSArray *)ids {
    for (NSString *name in _pages.allKeys) {
        if (![ids containsObject:name]) {
            [_pages[name] retire];
            [_pages removeObjectForKey:name];
        }
    }
}

- (NSDictionary *)sync:(NSDictionary *)request {
    NSString *key = request[@"active"];
    KHLinkPage *page = _pages[key];
    if (page != _active || !key.length) [_active detach];
    _active = nil;
    if (!key.length) return @{};
    if (![request[@"pages"] containsObject:key]) return nil;
    NSArray *rect = request[@"bounds"];
    if (![rect isKindOfClass:NSArray.class] || rect.count != 4) return nil;
    for (id value in rect) if (![value isKindOfClass:NSNumber.class]) return nil;
    _bounds = NSMakeRect([rect[0] doubleValue], [rect[1] doubleValue], [rect[2] doubleValue], [rect[3] doubleValue]);
    if (NSIsEmptyRect(_bounds) || NSMinX(_bounds) < 0 || NSMinY(_bounds) < 0 ||
        NSMaxX(_bounds) > 1.000001 || NSMaxY(_bounds) > 1.000001) return nil;
    NSRect frame = self.frame;
    if (NSIsEmptyRect(frame)) return nil;
    if (!page) {
        if (![request[@"url"] isKindOfClass:NSString.class]) return nil;
        NSURL *url = [NSURL URLWithString:request[@"url"]];
        if (!webURL(url)) return nil;
        page = [[KHLinkPage alloc] initWithURL:url];
        if (!page) return nil;
        _pages[key] = page;
    } else {
        [page act:request[@"action"]];
    }
    _active = page;
    NSDictionary *status = page.status;
    if (page.failure || [status[@"close"] boolValue]) [page detach];
    else {
        if (!NSEqualRects(page.frame, frame)) page.frame = frame;
        if (!page.superview) [_owner.contentView addSubview:page positioned:NSWindowAbove relativeTo:_host];
        page.hidden = NO;
    }
    return status;
}
@end

// The Wails web view is a direct child of the content view. An application
// lock replaces that entire hierarchy. Never attach a preview to the cover.
static WKWebView *hostView(NSWindow *owner) {
    if (NSApp.hidden || owner.miniaturized || !owner.visible) return nil;
    for (NSView *view in owner.contentView.subviews) {
        if (view.window == owner && [view isKindOfClass:WKWebView.class] && ![view isKindOfClass:KHLinkPage.class])
            return (WKWebView *)view;
    }
    return nil;
}

static NSDictionary *syncPanel(NSWindow *owner, NSDictionary *request) {
    KHLinkPanel *panel = objc_getAssociatedObject(owner, &linkKey);
    // Retire closed tabs even while the host is obscured. A temporary
    // cover retains the original host, but a deallocated host cannot return.
    if (panel && !panel.host) {
        [panel retire:nil];
        panel = nil;
    }
    if (![request[@"pages"] isKindOfClass:NSArray.class] || ![request[@"pages"] count]) {
        [panel retire:nil];
        return @{};
    }
    [panel retainPages:request[@"pages"]];
    // A screenshot or minimization temporarily hides the owner. Preserve
    // tabs and let a subsequent layout update present them again.
    if (NSApp.hidden || owner.miniaturized || !owner.visible) {
        [panel.active detach];
        return panel.pages[request[@"active"]].status ?: @{};
    }
    WKWebView *host = hostView(owner);
    if (!host) {
        [panel.active detach];
        // A temporary native cover can precede the miniaturized flag.
        // The real lock and close events retire the panel independently.
        return panel.host ? @{} : nil;
    }
    if (panel && panel.host != host) {
        [panel retire:nil];
        panel = nil;
    }
    if (!panel) {
        panel = [[KHLinkPanel alloc] initWithHost:host];
        objc_setAssociatedObject(owner, &linkKey, panel, OBJC_ASSOCIATION_RETAIN_NONATOMIC);
    }
    NSDictionary *status = [panel sync:request];
    if (!status) [panel.pages[request[@"active"]] detach];
    return status;
}

char *kh_link_sync(void *handle, const char *json) {
    if (!NSThread.isMainThread || !handle || !json) return NULL;
    @autoreleasepool {
        NSData *input = [NSData dataWithBytes:json length:strlen(json)];
        NSDictionary *request = [NSJSONSerialization JSONObjectWithData:input options:0 error:nil];
        if (![request isKindOfClass:NSDictionary.class] || ![request[@"active"] isKindOfClass:NSString.class]) return NULL;
        NSDictionary *status = syncPanel((__bridge NSWindow *)handle, request);
        if (!status) return NULL;
        NSData *result = [NSJSONSerialization dataWithJSONObject:status options:0 error:nil];
        return result ? strdup([[NSString alloc] initWithData:result encoding:NSUTF8StringEncoding].UTF8String) : NULL;
    }
}

bool kh_link_external(void *handle, const char *address) {
    if (!NSThread.isMainThread || !handle || !address || !hostView((__bridge NSWindow *)handle)) return false;
    @autoreleasepool {
        NSString *raw = [NSString stringWithUTF8String:address];
        NSURL *url = raw ? [NSURL URLWithString:raw] : nil;
        if (!webURL(url)) return false;
        // Resolve the system browser independently of any site-specific app.
        NSWorkspace *workspace = NSWorkspace.sharedWorkspace;
        NSURL *browser = [workspace URLForApplicationToOpenURL:[NSURL URLWithString:@"https://example.invalid/"]];
        if (!browser) return false;
        NSWorkspaceOpenConfiguration *options = NSWorkspaceOpenConfiguration.configuration;
        options.addsToRecentItems = NO;
        [workspace openURLs:@[url] withApplicationAtURL:browser configuration:options
           completionHandler:^(NSRunningApplication *app, NSError *error) {
            if (error) dispatch_async(dispatch_get_main_queue(), ^{ NSBeep(); });
        }];
        return true;
    }
}
