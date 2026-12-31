//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <CoreGraphics/CoreGraphics.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#include <unistd.h>
#include "darwin.h"

// ScreenCaptureKit owns the asynchronous blocks. Keep the native request
// alive until any late callback returns. No callback receives Go memory.
@interface KHSnapshotResult : NSObject {
@public
    dispatch_semaphore_t done;
    CGImageRef pixels;
    BOOL canceled;
    BOOL denied;
}
@end

@implementation KHSnapshotResult
- (instancetype)init {
    if ((self = [super init])) {
        done = dispatch_semaphore_create(0);
    }
    return self;
}
- (void)dealloc {
    if (pixels) CGImageRelease(pixels);
    dispatch_release(done);
    [super dealloc];
}
@end

bool kh_permission(bool prompt) {
    if (@available(macOS 14.0, *)) {
        return CGPreflightScreenCaptureAccess() || (prompt && CGRequestScreenCaptureAccess());
    }
    return false;
}

int kh_pointer(int *x, int *y) {
    if (@available(macOS 14.0, *)) {
        if (!kh_permission(false)) return -1;
        CGEventRef event = CGEventCreate(NULL);
        if (!event) return 0;
        CGPoint point = CGEventGetLocation(event);
        CFRelease(event);
        *x = (int)floor(point.x);
        *y = (int)floor(point.y);
        return 1;
    }
    return 0;
}

KHSnap kh_begin(uint32_t display, KHRect bounds, int width, int height, bool includeApp) {
    if (@available(macOS 14.0, *)) {
        @autoreleasepool {
            if (!CGDisplayIsActive(display) || !CGRectEqualToRect(CGDisplayBounds(display),
                CGRectMake(bounds.x, bounds.y, bounds.w, bounds.h))) return NULL;
            // Load on demand so that older versions can still start the app.
            if (![[NSBundle bundleWithPath:@"/System/Library/Frameworks/ScreenCaptureKit.framework"] load]) return NULL;
            Class content = NSClassFromString(@"SCShareableContent");
            Class manager = NSClassFromString(@"SCScreenshotManager");
            if (!content || !manager) return NULL;
            KHSnapshotResult *result = [KHSnapshotResult new];
            [content getShareableContentExcludingDesktopWindows:NO onScreenWindowsOnly:YES
                completionHandler:^(SCShareableContent *list, NSError *error) {
                @autoreleasepool {
                    @synchronized(result) {
                        if (result->canceled) return;
                    }
                    if (error) {
                        result->denied = error.code == SCStreamErrorUserDeclined;
                        dispatch_semaphore_signal(result->done);
                        return;
                    }
                    for (SCDisplay *screen in list.displays) {
                        if (screen.displayID != display) continue;
                        NSArray *excluded = @[];
                        if (!includeApp) {
                            for (SCRunningApplication *app in list.applications) {
                                if (app.processID == getpid()) {
                                    excluded = @[app];
                                    break;
                                }
                            }
                        }
                        SCContentFilter *filter = [[NSClassFromString(@"SCContentFilter") alloc]
                            initWithDisplay:screen excludingApplications:excluded exceptingWindows:@[]];
                        SCStreamConfiguration *config = [NSClassFromString(@"SCStreamConfiguration") new];
                        config.width = width;
                        config.height = height;
                        config.showsCursor = NO;
                        [manager captureImageWithFilter:filter configuration:config
                            completionHandler:^(CGImageRef image, NSError *err) {
                                if (image && !err) result->pixels = CGImageRetain(image);
                                result->denied = err.code == SCStreamErrorUserDeclined;
                                dispatch_semaphore_signal(result->done);
                            }];
                        [filter release];
                        [config release];
                        return;
                    }
                    dispatch_semaphore_signal(result->done);
                }
            }];
            return result;
        }
    }
    return NULL;
}

int kh_poll(KHSnap opaque) {
    KHSnapshotResult *r = opaque;
    if (dispatch_semaphore_wait(r->done,dispatch_time(DISPATCH_TIME_NOW, 50 * NSEC_PER_MSEC)) != 0) return 0;
    if (r->pixels) return 1;
    return r->denied || !kh_permission(false) ? -2 : -1;
}

void kh_close(KHSnap opaque) {
    KHSnapshotResult *r = opaque;
    @synchronized(r) {r->canceled = YES;}
    [r release];
}

bool kh_pixels(KHSnap opaque, unsigned char *dst, int width, int height) {
    CGImageRef image = ((KHSnapshotResult*)opaque)->pixels;
    if (CGImageGetWidth(image) != width || CGImageGetHeight(image) != height) return false;
    CGColorSpaceRef color = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    if (!color) return false;
    CGContextRef ctx = CGBitmapContextCreate(dst, width, height, 8, 4 * width, color,
        kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
    CGColorSpaceRelease(color);
    if (!ctx) return false;
    CGContextDrawImage(ctx,CGRectMake(0,0,width,height),image);
    CGContextRelease(ctx);
    return true;
}

// Only geometry crosses the bridge. Do not read titles or other metadata.
int kh_windows(KHRect *dst, int capacity, bool includeApp) {
    @autoreleasepool {
        CFArrayRef windows = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
        int count = 0;
        for (NSDictionary *w in (NSArray*)windows) {
            if (count >= capacity) break;
            if ([w[(id)kCGWindowLayer] intValue] != 0 || [w[(id)kCGWindowAlpha] doubleValue] <= 0) continue;
            if (!includeApp && [w[(id)kCGWindowOwnerPID] intValue] == getpid()) continue;
            CGRect rect;
            CFDictionaryRef bounds = (CFDictionaryRef)w[(id)kCGWindowBounds];
            if (!bounds || !CGRectMakeWithDictionaryRepresentation(bounds, &rect)) continue;
            rect = CGRectIntegral(rect);
            if (rect.size.width < 2 || rect.size.height < 2) continue;
            dst[count++] = (KHRect){rect.origin.x, rect.origin.y, rect.size.width, rect.size.height};
        }
        if (windows) CFRelease(windows);
        return count;
    }
}
