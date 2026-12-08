#!/bin/bash
# setup_atl.sh — build the Android Translation Layer with the no-adb driver
# hook enabled, entirely in a userspace prefix (no root required).
#
# Tested on Debian 13 (trixie), x86_64. The script:
#   1. extracts the Debian dependency closure (gtk4, webkitgtk-6.0, ...)
#      into ./sysroot            — prebuilt, minutes
#   2. builds wolfSSL (JNI)      — source, ~10 min
#   3. builds bionic_translation — source, ~2 min
#   4. builds art_standalone     — source, ~30-60 min (ART + libcore)
#   5. applies the driver-hook patch from this directory
#   6. builds ATL with meson into ./prefix
#
# Result: ./prefix/bin/android-translation-layer — an ATL launcher whose
# --agentdroid-driver=<address> flag serves the driver hook contract of
# core/driver/noadb/hook.go.
#
# Usage:  setup_atl.sh [workdir]     (default: ./atl-build)
set -euo pipefail

WORK="${1:-$PWD/atl-build}"
ATL_SRC="${ATL_SRC:-$WORK/src}"          # ATL checkout (cloned if missing)
PATCH_DIR="$(cd "$(dirname "$0")" && pwd)"
SYS="$WORK/sysroot"
PREFIX="$WORK/prefix"
JOBS="${JOBS:-2}"
ARCH_LIB=x86_64-linux-gnu

# Upstream pins. wolfSSL is pinned by tag; the other three upstreams are
# pinned to the recorded commit SHAs below (verified 2026-12-09) so fresh
# builds are reproducible and a broken or compromised upstream HEAD cannot
# silently poison them. Override the env vars to move a pin consciously.
WOLFSSL_REF="${WOLFSSL_REF:-v5.8.2-stable}"
BIONIC_SHA="${BIONIC_TRANSLATION_SHA:-764bd6c823fb1270dd1f19f4d23570fc7e4c7e43}"
ART_SHA="${ART_STANDALONE_SHA:-381138f574985b593eaaa64ad5660cfc4040d4b4}"
ATL_SHA="${ATL_SHA:-b87f0455fda749b8138eba52dee45e0105861656}"

# clone_pin clones (full clone — a pinned SHA is not fetchable shallow on
# every host) and checks out the recorded commit; idempotent across runs.
clone_pin() { # url dir sha
  if [ ! -d "$2" ]; then
    git clone "$1" "$2"
    git -C "$2" checkout -q "$3"
  fi
}

mkdir -p "$WORK" && cd "$WORK"

# --- 1. userspace sysroot: the full Debian dependency closure -------------
if [ ! -f "$SYS/usr/include/gtk-4.0/gtk/gtk.h" ]; then
  echo "== [1/6] extracting the Debian dependency closure into the sysroot"
  mkdir -p debs apt-lists
  PKGS=(meson ninja-build build-essential autoconf automake libtool pkg-config
    default-jdk-headless libegl-dev libbsd-dev libunwind-dev libelf-dev
    libicu-dev libssl-dev libexpat1-dev zip liblz4-dev liblzma-dev libcap-dev
    python-is-python3 libasm-java libgetopt-java
    libasound2-dev libavcodec-dev libdrm-dev libglib2.0-dev libgtk-4-dev
    libgudev-1.0-dev libopenxr-dev libportal-dev libportal-gtk4-dev
    libsqlite3-dev libwebkitgtk-6.0-dev libsecret-1-dev libspeechd-dev
    libvulkan-dev libgl-dev libwayland-dev libfontconfig-dev libswscale-dev
    libepoxy-dev libwebp-dev
    xvfb x11-utils imagemagick)
  APT=(-o "Dir::State::Status=/dev/null" -o "Dir::State::lists=$WORK/apt-lists"
       -o Debug::NoLocking=1 -o "Dir::Cache::archives=$WORK/debs")
  apt-get "${APT[@]}" update
  # pretend nothing is installed so apt resolves the complete closure
  apt-get "${APT[@]}" --download-only --reinstall install "${PKGS[@]}" -y
  for d in debs/*.deb; do dpkg -x "$d" "$SYS"; done
  # libtoolize from the sysroot needs its data dir pointed at itself
  ln -sfn ../aclocal "$SYS/usr/share/libtool/m4"
fi

# --- common environment ----------------------------------------------------
export JAVA_HOME="$SYS/usr/lib/jvm/java-21-openjdk-amd64"
export PATH="$JAVA_HOME/bin:$SYS/usr/bin:$PREFIX/bin:$PATH"
export PKG_CONFIG_PATH="$SYS/usr/lib/$ARCH_LIB/pkgconfig:$SYS/usr/lib/pkgconfig:$SYS/usr/share/pkgconfig"
export CPPFLAGS="-I$SYS/usr/include -I$SYS/usr/include/$ARCH_LIB"
export CFLAGS="-I$SYS/usr/include -I$SYS/usr/include/$ARCH_LIB -O2"
export CXXFLAGS="$CFLAGS"
export LDFLAGS="-L$SYS/usr/lib/$ARCH_LIB -Wl,-rpath-link,$SYS/usr/lib/$ARCH_LIB"
export LD_LIBRARY_PATH="$SYS/usr/lib/$ARCH_LIB:$SYS/usr/lib:$SYS/lib/$ARCH_LIB"
export LIBRARY_PATH="$SYS/usr/lib:$SYS/usr/lib/$ARCH_LIB"
export CPATH="$SYS/usr/include/$ARCH_LIB:$SYS/usr/include"
export ACLOCAL_PATH="$SYS/usr/share/aclocal:/usr/share/aclocal"
export _lt_pkgdatadir="$SYS/usr/share/libtool"
export PYTHONPATH="$SYS/usr/lib/python3/dist-packages"

# --- 2. wolfSSL (JNI-enabled) ----------------------------------------------
if [ ! -f "$SYS/usr/lib/libwolfssl.so" ]; then
  echo "== [2/6] building wolfSSL (JNI)"
  [ -d wolfssl ] || git clone --depth 1 -b "$WOLFSSL_REF" \
    https://github.com/wolfSSL/wolfssl.git wolfssl
  ( cd wolfssl && autoreconf -i &&
    ./configure --prefix="$SYS/usr" \
      --disable-opensslall --disable-opensslextra \
      --enable-aescbc-length-checks --enable-curve25519 --enable-ed25519 \
      --enable-ed25519-stream --enable-oldtls --enable-base64encode \
      --enable-tlsx --enable-scrypt --disable-examples --enable-crl \
      --enable-sessioncerts --enable-certgen --enable-certext --enable-jni &&
    make -j"$JOBS" && make install )
fi

# --- 3. bionic_translation --------------------------------------------------
if [ ! -f "$SYS/usr/lib/$ARCH_LIB/libdl_bio.so" ]; then
  echo "== [3/6] building bionic_translation @ $BIONIC_SHA"
  clone_pin https://gitlab.com/android_translation_layer/bionic_translation.git \
    bionic_translation "$BIONIC_SHA"
  ( cd bionic_translation && meson setup build --prefix="$SYS/usr" &&
    ninja -C build -j"$JOBS" && meson install -C build )
fi

# --- 4. art_standalone ------------------------------------------------------
if [ ! -f "$SYS/usr/bin/dalvikvm64" ]; then
  echo "== [4/6] building art_standalone @ $ART_SHA (the long step)"
  clone_pin https://gitlab.com/android_translation_layer/art_standalone.git \
    art_standalone "$ART_SHA"
  [ -d wolfssl ] || git clone --depth 1 -b "$WOLFSSL_REF" \
    https://github.com/wolfSSL/wolfssl.git wolfssl
  # wolfssljni expects the wolfssl sources at external/wolfssl
  ln -sfn "$WORK/wolfssl" art_standalone/external/wolfssl
  # two small gcc-15 fixes for the vendored liblog (C99 decl + stdbool)
  sed -i 's|if (char \*liblog_color = getenv("LIBLOG_COLOR")) {|char *liblog_color = getenv("LIBLOG_COLOR");\n\tif (liblog_color != NULL) {|' \
    art_standalone/system/core/liblog/fake_log_device.c
  grep -q stdbool.h art_standalone/system/core/liblog/fake_log_device.c || \
    sed -i 's|#include <ctype.h>|#include <ctype.h>\n#include <stdbool.h>|' \
      art_standalone/system/core/liblog/fake_log_device.c
  ( cd art_standalone && make ____PREFIX="$SYS/usr" ____LIBDIR=lib/$ARCH_LIB -j"$JOBS" &&
    make ____PREFIX="$SYS/usr" ____LIBDIR=lib/$ARCH_LIB install )
fi

# --- 5. ATL sources + the driver-hook patch ---------------------------------
echo "== [5/6] applying the driver-hook patch"
clone_pin https://gitlab.com/android_translation_layer/android_translation_layer.git \
  "$ATL_SRC" "$ATL_SHA"
python3 "$PATCH_DIR/apply_hook.py" "$ATL_SRC"

# --- 6. build ---------------------------------------------------------------
echo "== [6/6] building ATL"
# Idempotent across re-runs (setup only into a fresh build dir) and loud
# about configure failures — a swallowed meson error used to surface as a
# confusing ninja failure one step later.
[ -d build ] || meson setup build --prefix="$PREFIX" -Dasm_jar_path="$SYS/usr/share/java/asm.jar" -Dasm_tree_jar_path="$SYS/usr/share/java/asm-tree.jar" -Dgetopt_jar_path="$SYS/usr/share/java/gnu-getopt.jar"
ninja -C build -j"$JOBS"
meson install -C build

echo
echo "ATL launcher with the driver hook: $PREFIX/bin/android-translation-layer"
echo "Smoke test (needs an X display, e.g. xvfb-run -a):"
echo "  AGENTDROID_HOOK_TOKEN=\$(head -c16 /dev/urandom | od -An -tx1 | tr -d ' \\n') \\"
echo "  RUN_FROM_BUILDDIR= LD_LIBRARY_PATH=$PREFIX/lib:$SYS/usr/lib/$ARCH_LIB \\"
echo "  $PREFIX/bin/android-translation-layer demo.apk --agentdroid-driver=@agentdroid-test"
echo "(the hook serves only clients that present AGENTDROID_HOOK_TOKEN in a"
echo " hello handshake — see core/docs/ADAPTERS.md)"
