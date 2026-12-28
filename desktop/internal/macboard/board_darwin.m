//go:build darwin && cgo

#import <AppKit/AppKit.h>
#import <ImageIO/ImageIO.h>
#include "board.h"

static NSPasteboard *board(const char *name) {
    if (!*name) return NSPasteboard.generalPasteboard;
    return [NSPasteboard pasteboardWithName:@(name)];
}

void kh_board_release(const char *name) {
    @autoreleasepool {
        if (*name) [board(name) releaseGlobally];
    }
}

int64_t kh_board_version(const char *name) {
    @autoreleasepool {
        @try {
            NSPasteboard *pb = board(name);
            return pb ? pb.changeCount : -1;
        } @catch (NSException *exception) { return -1; }
    }
}

// Bound the raster before asking ImageIO to decode a native image.
static NSData *toPNG(NSData *data) {
    if (!data.length || data.length > (128 << 20)) return nil;
    CGImageSourceRef source = CGImageSourceCreateWithData((__bridge CFDataRef)data, NULL);
    if (!source) return nil;
    NSDictionary *info = CFBridgingRelease(CGImageSourceCopyPropertiesAtIndex(source, 0, NULL));
    NSUInteger width = [info[(__bridge id)kCGImagePropertyPixelWidth] unsignedIntegerValue];
    NSUInteger height = [info[(__bridge id)kCGImagePropertyPixelHeight] unsignedIntegerValue];
    BOOL fits = width && height && width <= 8192 && height <= 8192 && width * height <= (16 << 20);
    NSUInteger orientation = [info[(__bridge id)kCGImagePropertyOrientation] unsignedIntegerValue];
    CGImageRef image = NULL;
    if (fits && orientation > 1 && orientation <= 8) {
        // Apply EXIF transforms to the pixels before losing the metadata.
        NSDictionary *options = @{
            (__bridge id)kCGImageSourceCreateThumbnailFromImageAlways: @YES,
            (__bridge id)kCGImageSourceCreateThumbnailWithTransform: @YES,
            (__bridge id)kCGImageSourceThumbnailMaxPixelSize: @(MAX(width, height))
        };
        image = CGImageSourceCreateThumbnailAtIndex(source, 0, (__bridge CFDictionaryRef)options);
    } else if (fits) {
        image = CGImageSourceCreateImageAtIndex(source, 0, NULL);
    }
    CFRelease(source);
    if (!image) return nil;
    width = CGImageGetWidth(image);
    height = CGImageGetHeight(image);
    if (width > 8192 || height > 8192 || width * height > (16 << 20)) {
        CGImageRelease(image);
        return nil;
    }
    NSMutableData *result = [NSMutableData data];
    CGImageDestinationRef dest = CGImageDestinationCreateWithData((__bridge CFMutableDataRef)result, CFSTR("public.png"), 1, NULL);
    if (dest) CGImageDestinationAddImage(dest, image, NULL);
    BOOL ok = dest && CGImageDestinationFinalize(dest);
    if (dest) CFRelease(dest);
    CGImageRelease(image);
    return ok ? result : nil;
}

bool kh_board_read(const char *name, int64_t version, size_t textLimit, size_t pngLimit, KHCopy *copy) {
    @autoreleasepool {
        @try {
            NSPasteboard *pb = board(name);
            if (!pb || pb.changeCount != version) return false;
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 150400
            if (@available(macOS 15.4, *)) {
                if (pb.accessBehavior == NSPasteboardAccessBehaviorAlwaysDeny) return false;
            }
#endif
            NSPasteboardType type = [pb availableTypeFromArray:@[NSPasteboardTypePNG, NSPasteboardTypeTIFF,
                                                               @"public.jpeg", @"public.heic", NSPasteboardTypeString]];
            if (!type) return pb.changeCount == version;
            BOOL image = ![type isEqualToString:NSPasteboardTypeString];
            NSData *data = [pb dataForType:type];
            if (!data) return false;
            if (image && ![type isEqualToString:NSPasteboardTypePNG]) data = toPNG(data);
            if (pb.changeCount != version) return false;
            if (!data.length || data.length > (image ? pngLimit : textLimit)) return true;
            void *bytes = malloc(data.length);
            if (!bytes) return false;
            *copy = (KHCopy){memcpy(bytes, data.bytes, data.length), (int)data.length, image};
            return true;
        } @catch (NSException *exception) { return false; }
    }
}

int64_t kh_board_write(const char *name, int64_t version, const char *type, const void *data, size_t size) {
    @autoreleasepool {
        @try {
            NSPasteboardItem *item = [NSPasteboardItem new];
            if (![item setData:[NSData dataWithBytes:data length:size] forType:@(type)] ||
                ![item setData:NSData.data forType:@"org.nspasteboard.TransientType"]) return -1;
            NSPasteboard *pb = board(name);
            if (!pb || pb.changeCount != version) return -1;
            // Keep remote copies out of Universal Clipboard. Report our own
            // generation even if another app copies again just after writing.
            NSInteger own = [pb prepareForNewContentsWithOptions:NSPasteboardContentsCurrentHostOnly];
            if (own < 0 || pb.changeCount != own || ![pb writeObjects:@[item]]) return -1;
            return own;
        } @catch (NSException *exception) { return -1; }
    }
}
