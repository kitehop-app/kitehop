#include <stdint.h>
#include <stdbool.h>

enum { KHAccepted, KHCancelled, KHBusy, KHUnavailable };
bool kh_lock_install(void *owner, uintptr_t id, bool enabled, bool zh);
void kh_lock_change(void *owner, uintptr_t request, bool enabled, bool zh);
void kh_lock_cancel(void *owner, uintptr_t request);
void kh_lock_language(void *owner, bool zh);
void kh_lock_save(void *owner, const char *name, uintptr_t token);
void kh_lock_selection(uintptr_t token, char *path);

void kh_lock_state(uintptr_t id, bool locked, bool closed);
bool kh_lock_finish(uintptr_t request, int result);
