/* driver_hook.h — the no-adb driver hook relay (see noadb/atl/README.md) */

#ifndef DRIVER_HOOK_H
#define DRIVER_HOOK_H

/* spec: the address from --agentdroid-driver; '@name' is an abstract Unix
 * socket, anything else a filesystem socket path. Binds it and relays to
 * the Java hook endpoint until the process exits. */
void driver_hook_start(const char *spec);

#endif
