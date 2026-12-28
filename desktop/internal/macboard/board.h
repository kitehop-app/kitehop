#include <stdlib.h>
#include <stdint.h>
#include <stdbool.h>

typedef struct { void *bytes; int size; bool image; } KHCopy;

int64_t kh_board_version(const char *name);
bool kh_board_read(const char *name, int64_t version, size_t textLimit, size_t pngLimit, KHCopy *copy);
int64_t kh_board_write(const char *name, int64_t version, const char *type, const void *data, size_t size);
void kh_board_release(const char *name);
