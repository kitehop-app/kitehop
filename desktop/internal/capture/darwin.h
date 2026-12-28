#include <stdint.h>
#include <stdbool.h>

typedef struct {int x,y,w,h;} KHRect;
typedef void *KHSnap;
bool kh_permission(bool prompt);
int kh_pointer(int *x, int *y);
KHSnap kh_begin(uint32_t display, KHRect bounds, int width, int height, bool includeApp);
int kh_poll(KHSnap opaque);
void kh_close(KHSnap opaque);
bool kh_pixels(KHSnap opaque, unsigned char *dst, int width, int height);
int kh_windows(KHRect *dst, int capacity, bool includeApp);
