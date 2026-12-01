#!/usr/bin/env python3
"""Apply the no-adb driver-hook patch to an ATL checkout.

Anchor-based: every hunk looks for its exact upstream anchor text and
replaces it with the hooked version. Unknown upstream versions fail loudly
(exit 1) instead of silently producing a broken tree. Idempotent: already
applied hunks are detected and skipped.

Usage: apply_hook.py /path/to/android_translation_layer
"""

import pathlib
import sys

# (file, anchor, replacement, description)
HUNKS = [
    (
        "src/main-executable/main.c",
        "#include <cairo-svg.h>\n#include <gdk/wayland/gdkwayland.h>\n#include <gtk/gtk.h>",
        "#include <cairo-svg.h>\n#include <gdk/wayland/gdkwayland.h>\n#include <gtk/gtk.h>\n\n#include \"driver_hook.h\"",
        "main.c: include the driver hook relay header",
    ),
    (
        "src/main-executable/main.c",
        "\tchar **extra_string_keys;\n\tchar *sdk_int;\n};",
        "\tchar **extra_string_keys;\n\tchar *sdk_int;\n\tchar *driver_hook_addr;\n};",
        "launcher option struct: driver hook address field",
    ),
    (
        "src/main-executable/main.c",
        '{ "sdk-int",           0 , 0, G_OPTION_ARG_STRING,       &d->sdk_int,',
        '{ "agentdroid-driver", 0, 0, G_OPTION_ARG_STRING,       &d->driver_hook_addr,          "serve the agentdroid no-adb driver hook on the given address (abstract unix socket @name)",         "HOOK_ADDRESS" },\n\t\t{ "sdk-int",           0 , 0, G_OPTION_ARG_STRING,       &d->sdk_int,',
        "launcher option table: --agentdroid-driver flag",
    ),
    (
        "src/main-executable/main.c",
        'J__Runtime__loadLibrary(env, java_runtime, _JSTRING("translation_layer_main"), class_loader);',
        'J__Runtime__loadLibrary(env, java_runtime, _JSTRING("translation_layer_main"), class_loader);\n\n\t/* the agentdroid no-adb driver hook (optional; see noadb/atl in the CLI repo) */\n\tif (d->driver_hook_addr) {\n\t\tchar *hook_portfile = g_strdup_printf("/tmp/agentdroid-hook-%d.port", getpid());\n\t\tsetenv("AGENTDROID_HOOK_PORTFILE", hook_portfile, 1);\n\t\tjclass driver_class = (*env)->FindClass(env, "android/atl/AgentDroidDriver");\n\t\tif (driver_class) {\n\t\t\tjmethodID driver_start = (*env)->GetStaticMethodID(env, driver_class, "start", "()V");\n\t\t\tif (driver_start)\n\t\t\t\t(*env)->CallStaticVoidMethod(env, driver_class, driver_start);\n\t\t\tif ((*env)->ExceptionCheck(env)) {\n\t\t\t\t(*env)->ExceptionDescribe(env);\n\t\t\t\t(*env)->ExceptionClear(env);\n\t\t\t}\n\t\t\t(*env)->DeleteLocalRef(env, driver_class);\n\t\t} else {\n\t\t\t(*env)->ExceptionClear(env);\n\t\t\tfprintf(stderr, "agentdroid: android/atl/AgentDroidDriver not on the classpath\\n");\n\t\t}\n\t\tdriver_hook_start(d->driver_hook_addr);\n\t\tg_free(hook_portfile);\n\t}',
        "launcher startup: start the Java hook and the socket relay",
    ),
    (
        "src/api-impl/android/view/WindowManagerImpl.java",
        "\t\tview.onAttachedToWindow();\n\t\tRect displayFrame = new Rect();",
        "\t\tview.onAttachedToWindow();\n\t\tandroid.atl.AgentDroidDriver.onRootAdded(view);\n\t\tRect displayFrame = new Rect();",
        "window registry: report window roots on addView",
    ),
    (
        "src/api-impl/android/view/WindowManagerImpl.java",
        "\tpublic void removeView(View view) {\n\t\tnative_removeView(view.widget);",
        "\tpublic void removeView(View view) {\n\t\tandroid.atl.AgentDroidDriver.onRootRemoved(view);\n\t\tnative_removeView(view.widget);",
        "window registry: drop window roots on removeView",
    ),
    (
        "src/api-impl/android/app/Activity.java",
        "\t\tactivity.window.set_native_window(native_window);",
        "\t\tactivity.window.set_native_window(native_window);\n\t\tandroid.atl.AgentDroidDriver.onActivityCreated(activity);",
        "activity registry: track activities at creation",
    ),
    (
        "src/api-impl/android/app/Activity.java",
        '\t\tSlog.i(TAG, "- onDestroy - yay!");\n',
        '\t\tSlog.i(TAG, "- onDestroy - yay!");\n\t\tandroid.atl.AgentDroidDriver.onActivityDestroyed(this);\n',
        "activity registry: untrack activities at destruction",
    ),
    (
        "src/api-impl-jni/app/android_app_Activity.c",
        "static void activity_update_current(JNIEnv *env)\n{\n\tjobject activity_new = activity_backlog ? g_list_first(activity_backlog)->data : NULL;",
        "static void activity_update_current(JNIEnv *env)\n{\n\t/* re-entrancy guard: pumping GTK events from inside a lifecycle callback\n\t * (WebView init does) can re-enter here and run onStart/onResume while\n\t * the app's onCreate is still on the stack - androidx then refuses the\n\t * app's lifecycle registration. The outer call finishes the work. */\n\tstatic gboolean updating = FALSE;\n\tif (updating)\n\t\treturn;\n\tupdating = TRUE;\n\tjobject activity_new = activity_backlog ? g_list_first(activity_backlog)->data : NULL;",
        "activity_update_current: guard against re-entrant lifecycle dispatch",
    ),
    (
        "src/api-impl-jni/app/android_app_Activity.c",
        "\t\tif (activity_new && _GET_BOOL_FIELD(activity_new, \"finishing\"))\n\t\t\treturn;",
        "\t\tif (activity_new && _GET_BOOL_FIELD(activity_new, \"finishing\")) {\n\t\t\tupdating = FALSE;\n\t\t\treturn;\n\t\t}",
        "activity_update_current: clear the guard on the early return",
    ),
]

# new files copied alongside this script
NEW_FILES = [
    ("AgentDroidDriver.java", "src/api-impl/android/atl/AgentDroidDriver.java"),
    ("driver_hook.c", "src/main-executable/driver_hook.c"),
    ("driver_hook.h", "src/main-executable/driver_hook.h"),
]

DX_ANCHOR = "['dx', '--dex', '--incremental'"
DX_LINE = "['dx', '--dex', '--min-sdk-version', '26', '--incremental'"

MESON_ANCHOR = "'src/main-executable/libc_bio_path_overrides.c',"
MESON_LINE = "'src/main-executable/driver_hook.c',"


def main() -> int:
    if len(sys.argv) != 2 or not (pathlib.Path(sys.argv[1]) / "meson.build").exists():
        print("usage: apply_hook.py <atl checkout dir>", file=sys.stderr)
        return 2
    root = pathlib.Path(sys.argv[1]).resolve()
    here = pathlib.Path(__file__).resolve().parent

    for src, dst in NEW_FILES:
        target = root / dst
        target.parent.mkdir(parents=True, exist_ok=True)
        payload = (here / src).read_bytes()
        if target.exists() and target.read_bytes() == payload:
            print(f"  = {dst} (already identical)")
        else:
            target.write_bytes(payload)
            print(f"  + {dst}")

    mb = root / "meson.build"
    text = mb.read_text()
    if "driver_hook.c" in text:
        print("  = meson.build (already wired)")
    elif MESON_ANCHOR in text:
        mb.write_text(text.replace(MESON_ANCHOR, MESON_ANCHOR + "\n" + MESON_LINE, 1))
        print("  ~ meson.build: launcher sources include driver_hook.c")
    else:
        print("FAIL: meson.build anchor missing — upstream layout changed", file=sys.stderr)
        return 1
    # dx needs an explicit min-sdk or lambdas in the hook code fail to dex
    if "--min-sdk-version" not in text:
        mb.write_text(mb.read_text().replace(DX_ANCHOR, DX_LINE))
        print("  ~ meson.build: dx --min-sdk-version 26 (lambdas need it)")
    else:
        print("  = meson.build (dx min-sdk already set)")

    ok = True
    for rel, anchor, replacement, desc in HUNKS:
        p = root / rel
        text = p.read_text()
        if replacement in text:
            print(f"  = {rel}: {desc} (already applied)")
            continue
        if anchor not in text:
            print(f"FAIL: {rel}: anchor not found for: {desc}", file=sys.stderr)
            ok = False
            continue
        p.write_text(text.replace(anchor, replacement, 1))
        print(f"  ~ {rel}: {desc}")

    if not ok:
        return 1
    print("driver hook applied")
    return 0


if __name__ == "__main__":
    sys.exit(main())
