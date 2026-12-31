#import "../panel_darwin.m"
#include <assert.h>

static NSDictionary *window(int pid, int number, BOOL visible, int layer, NSRect frame) {
    return @{ (__bridge id)kCGWindowOwnerPID: @(pid), (__bridge id)kCGWindowNumber: @(number),
              (__bridge id)kCGWindowIsOnscreen: @(visible), (__bridge id)kCGWindowLayer: @(layer),
              (__bridge id)kCGWindowAlpha: @1, (__bridge id)kCGWindowBounds:
                  CFBridgingRelease(CGRectCreateDictionaryRepresentation(frame)) };
}

int main(void) {
    @autoreleasepool {
        NSRect bounds = NSMakeRect(-1240, -100, 790, 700);
        CGWindowID target = 0;
        NSArray *windows = @[
            window(9, 6, YES, 0, bounds),
            window(5, 5, NO, 0, bounds),
            window(5, 4, YES, 1, bounds),
            window(5, 3, YES, 0, NSMakeRect(0, 0, 180, 50)),
            window(5, 2, YES, 0, bounds),
            window(5, 1, YES, 0, bounds)
        ];
        NSRect settings = settingsRect(windows, 5, 900, &target);
        assert(target == 2);
        assert(NSEqualRects(settings, NSMakeRect(-1240, 300, 790, 700)));
        assert(NSIsEmptyRect(settingsRect(@[windows.lastObject], 5, 900, &target)));
        assert(NSIsEmptyRect(settingsRect(@[window(5, 2, NO, 0, bounds)], 5, 900, &target)));

        NSSize size = NSMakeSize(300, 270);
        NSRect screen = NSMakeRect(-1440, 0, 1440, 980);
        NSRect right = guideRect(settings, screen, size);
        assert(NSContainsRect(screen, right) && NSMinX(right) > NSMaxX(settings));
        settings.origin.x = -864;
        NSRect left = guideRect(settings, screen, size);
        assert(NSContainsRect(screen, left) && NSMaxX(left) < NSMinX(settings));
        NSRect top = guideRect(NSMakeRect(30, 20, 900, 520), NSMakeRect(0, 0, 990, 920), size);
        assert(NSMinY(top) > 540);
        NSRect fallback = guideRect(screen, screen, size);
        assert(NSContainsRect(screen, fallback) && NSMaxX(fallback) < NSMidX(screen));
        NSRect work = NSInsetRect(screen, 12, 12);
        for (NSValue *v in @[[NSValue valueWithRect:NSMakeRect(50, 100, 790, 600)],
                             [NSValue valueWithRect:NSMakeRect(-1370, 1150, 1280, 600)],
                             [NSValue valueWithRect:NSMakeRect(-1370, -700, 1280, 600)]]) {
            assert(NSContainsRect(work, guideRect(v.rectValue, screen, size)));
        }
        assert(NSIsEmptyRect(guideRect(screen, NSZeroRect, size)));
    }
}
