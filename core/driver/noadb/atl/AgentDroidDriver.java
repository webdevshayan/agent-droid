package android.atl;

/* The no-adb driver hook: serves the NDJSON contract of
 * core/driver/noadb/hook.go (see noadb/atl/README.md) so the agentdroid CLI
 * can launch, inspect and drive an APK as a plain Linux process — no adb,
 * no device, no emulator.
 *
 * The hook listens on loopback TCP (Java cannot bind abstract Unix sockets);
 * the launcher's C side (main.c, driver_hook.c) relays the driver's abstract
 * socket onto this endpoint. Enabled only when AGENTDROID_HOOK_PORTFILE is
 * set in the environment; without it this class stays completely inert.
 *
 * Authentication: every connection must open with a first-line
 * {"op":"hello","token":...} handshake whose token equals the
 * AGENTDROID_HOOK_TOKEN environment value the driver set for the launcher
 * (owner-readable on /proc, never a command line or a shared file); the
 * handshake itself stays silent on the wire — the driver writes hello and
 * op together and reads exactly one reply per op. Connections without a
 * valid hello get one authentication-error reply and a closed socket, so
 * a loopback peer that found the relay port can never drive the app.
 * The port file is written 0600 for the same reason.
 *
 * Wire contract (one JSON object per line, after the hello):
 *   request  {op, x, y, x2, y2, ms, text, code}
 *   response {ok, error?, tree?, png?} — tree is the uitree JSON schema
 *   (bounds are [x, y, width, height]), png is base64-encoded image data.
 */

import android.app.Activity;
import android.graphics.Rect;
import android.os.Handler;
import android.os.Looper;
import android.util.Slog;
import android.view.InputDevice;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.widget.EditText;
import android.widget.TextView;

import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.io.StringWriter;
import java.net.InetAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Paths;
import java.nio.file.StandardOpenOption;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.Base64;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

public final class AgentDroidDriver {
        private static final String TAG = "AgentDroidDriver";

        /* windows and activities currently alive, most recent last */
        private static final List<View> roots = new CopyOnWriteArrayList<>();
        private static final List<Activity> activities = new CopyOnWriteArrayList<>();
        /* the text field a tap landed on, remembered for the type operation */
        private static volatile TextView focused;

        private AgentDroidDriver() {}

        /* called from WindowManagerImpl.addView — every window root lands here */
        public static void onRootAdded(View view) {
                Slog.v(TAG, "onRootAdded " + view);
                if (view != null)
                        roots.add(view);
        }

        /* called from WindowManagerImpl.removeView */
        public static void onRootRemoved(View view) {
                if (view != null)
                        roots.remove(view);
        }

        /* called from Activity.internalCreateActivity */
        public static void onActivityCreated(Activity activity) {
                if (activity != null)
                        activities.add(activity);
        }

        /* called from Activity.onDestroy */
        public static void onActivityDestroyed(Activity activity) {
                if (activity != null)
                        activities.remove(activity);
        }

        /* start the hook server (called from the launcher via JNI, optional) */
        public static void start() {
                String portfile = System.getenv("AGENTDROID_HOOK_PORTFILE");
                if (portfile == null) {
                        Slog.v(TAG, "no AGENTDROID_HOOK_PORTFILE; hook stays inert");
                        return;
                }
                Thread t = new Thread(() -> serveForever(portfile), "AgentDroidDriver");
                t.setDaemon(true);
                t.start();
        }

        private static void serveForever(String portfile) {
                try {
                        ServerSocket server = new ServerSocket(0, 50, InetAddress.getByName("127.0.0.1"));
                        publishPort(portfile, server.getLocalPort());
                        Slog.v(TAG, "hook listening on 127.0.0.1:" + server.getLocalPort());
                        while (true) {
                                Socket conn = server.accept();
                                Thread h = new Thread(() -> serveConn(conn));
                                h.setDaemon(true);
                                h.start();
                        }
                } catch (Throwable e) {
                        Slog.e(TAG, "hook server died: " + e);
                }
        }

        /* publish the relay port owner-only: a world-readable port file let
         * any local user find and reach the hook, defeating the driver's
         * session trust boundary (which the hello token below enforces). */
        private static void publishPort(String portfile, int port) throws IOException {
                byte[] data = Integer.toString(port).getBytes(StandardCharsets.US_ASCII);
                try {
                        Files.write(Paths.get(portfile), data,
                                StandardOpenOption.CREATE, StandardOpenOption.TRUNCATE_EXISTING,
                                StandardOpenOption.WRITE,
                                PosixFilePermissions.asFileAttribute(
                                        PosixFilePermissions.fromString("rw-------")));
                } catch (UnsupportedOperationException | SecurityException e) {
                        // Non-POSIX or restricted filesystem: write anyway; the
                        // hello token still gates every connection.
                        Files.write(Paths.get(portfile), data,
                                StandardOpenOption.CREATE, StandardOpenOption.TRUNCATE_EXISTING,
                                StandardOpenOption.WRITE);
                }
        }

        /* the single reply an unauthenticated connection gets */
        private static final String HELLO_ERROR =
                "{\"ok\":false,\"error\":\"hook authentication required: send {\\\"op\\\":\\\"hello\\\",\\\"token\\\":\\\"<launch token>\\\"} first\"}";

        private static void serveConn(Socket conn) {
                try (BufferedReader in = new BufferedReader(new InputStreamReader(conn.getInputStream(), StandardCharsets.UTF_8), 64 * 1024);
                     OutputStream out = conn.getOutputStream()) {
                        if (!helloOk(in, out))
                                return; // unauthenticated: one error reply, then the socket closes
                        String line;
                        while ((line = in.readLine()) != null) {
                                if (line.length() > 1 << 20) { // 1 MiB line cap, mirrors the driver's bound
                                        writeResp(out, "{\"ok\":false,\"error\":\"request line over 1 MiB\"}\n");
                                        return;
                                }
                                String resp = dispatch(line);
                                writeResp(out, resp + "\n");
                                if (opOf(line).equals("close") && resp.startsWith("{\"ok\":true")) {
                                        // close acknowledged; the process-group kill is the authority
                                        // anyway, exit cleanly so the launcher stops with it
                                        System.exit(0);
                                }
                        }
                } catch (Throwable e) {
                        Slog.v(TAG, "hook connection ended: " + e);
                } finally {
                        try { conn.close(); } catch (IOException ignored) {}
                }
        }

        /* the hello handshake: the first line must carry the launch token the
         * driver put in AGENTDROID_HOOK_TOKEN; the handshake itself stays
         * silent on the wire. Without a configured token the hook serves
         * nobody — fail closed, exactly like the reference peer. */
        private static boolean helloOk(BufferedReader in, OutputStream out) throws IOException {
                String want = System.getenv("AGENTDROID_HOOK_TOKEN");
                String line = in.readLine();
                try {
                        Json hello = Json.parse(line == null ? "" : line);
                        if (want != null && !want.isEmpty()
                                        && "hello".equals(hello.optString("op"))
                                        && want.equals(hello.optString("token")))
                                return true;
                } catch (Throwable badHello) {
                        // fall through to the error reply
                }
                writeResp(out, HELLO_ERROR + "\n");
                return false;
        }

        /* the op name of one request line, used for the close handshake */
        private static String opOf(String line) {
                try {
                        return Json.parse(line).optString("op", "");
                } catch (Throwable e) {
                        return "";
                }
        }

        private static void writeResp(OutputStream out, String resp) {
                try {
                        out.write(resp.getBytes(StandardCharsets.UTF_8));
                        out.flush();
                } catch (IOException ignored) {}
        }

        /* runs one request; the heavy work happens on the main (GTK/Looper) thread */
        private static String dispatch(String line) {
                Json req;
                try {
                        req = Json.parse(line);
                } catch (Throwable e) {
                        return "{\"ok\":false,\"error\":\"bad request json: " + Json.escape(String.valueOf(e)) + "\"}";
                }
                String op = req.optString("op", "");
                try {
                        switch (op) {
                        case "snapshot":
                                return runOnUI(out -> treeJson(out));
                        case "tap":
                                return runOnUI(out -> doTap(req.optInt("x"), req.optInt("y"), out));
                        case "swipe":
                                return runOnUI(out -> doSwipe(req.optInt("x"), req.optInt("y"),
                                        req.optInt("x2"), req.optInt("y2"), req.optInt("ms", 300), out));
                        case "type":
                                return runOnUI(out -> doType(req.optString("text"), out));
                        case "key":
                                return runOnUI(out -> doKey(req.optInt("code"), out));
                        case "screenshot":
                                return runOnUI(out -> doScreenshot(out)); // capture must not race the UI thread
                        case "close":
                                return "{\"ok\":true}";
                        default:
                                return "{\"ok\":false,\"error\":\"unknown hook op \\\"" + Json.escape(op) + "\\\"\"}";
                        }
                } catch (Throwable e) {
                        return "{\"ok\":false,\"error\":\"" + Json.escape(op + ": " + e) + "\"}";
                }
        }

        /* run one job on the main looper and wait for its result */
        private static String runOnUI(UiJob job) {
                CountDownLatch done = new CountDownLatch(1);
                StringWriter result = new StringWriter(4096);
                new Handler(Looper.getMainLooper()).post(() -> {
                        try {
                                job.run(result);
                        } catch (Throwable e) {
                                result.write("{\"ok\":false,\"error\":\"" + Json.escape(String.valueOf(e)) + "\"}");
                        } finally {
                                done.countDown();
                        }
                });
                try {
                        if (!done.await(10, TimeUnit.SECONDS))
                                return "{\"ok\":false,\"error\":\"hook job timed out on the ui thread\"}";
                } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                        return "{\"ok\":false,\"error\":\"hook interrupted\"}";
                }
                return result.toString();
        }

        private interface UiJob {
                void run(StringWriter out);
        }

        /* ---------- operations ---------- */

        private static View topRoot() {
                if (roots.isEmpty())
                        return null;
                return roots.get(roots.size() - 1);
        }

        /* the root view to drive: a tracked window root, or the decor view of
         * the tracked activity. The fallback matters because ATL attaches an
         * activity's decor to the display through its native window path, which
         * never calls WindowManagerImpl.addView — the roots list can be empty
         * while a perfectly drivable window is on screen. */
        private static View activeRoot() {
                View root = topRoot();
                if (root != null)
                        return root;
                Activity a = topActivity();
                if (a == null)
                        return null;
                try {
                        return a.getWindow().getDecorView();
                } catch (Throwable e) {
                        Slog.v(TAG, "decor root unavailable: " + e);
                        return null;
                }
        }

        private static Activity topActivity() {
                if (activities.isEmpty())
                        return null;
                return activities.get(activities.size() - 1);
        }

        private static void treeJson(StringWriter out) {
                View root = activeRoot();
                if (root == null) {
                        out.write("{\"ok\":false,\"error\":\"no window is open\"}");
                        return;
                }
                out.write("{\"ok\":true,\"tree\":");
                writeNode(root, out);
                out.write("}");
        }

        private static void writeNode(View v, StringWriter out) {
                Rect r = new Rect();
                v.getGlobalVisibleRect(r);
                out.write("{\"class\":\"" + Json.escape(v.getClass().getName()) + "\"");
                if (v instanceof TextView) {
                        CharSequence text = ((TextView) v).getText();
                        if (text != null && text.length() > 0)
                                out.write(",\"text\":\"" + Json.escape(text.toString()) + "\"");
                }
                CharSequence desc = v.getContentDescription();
                if (desc != null && desc.length() > 0)
                        out.write(",\"content_desc\":\"" + Json.escape(desc.toString()) + "\"");
                String rid = resourceIdOf(v);
                if (rid != null)
                        out.write(",\"resource_id\":\"" + Json.escape(rid) + "\"");
                if (r.width() > 0 || r.height() > 0)
                        out.write(",\"bounds\":[" + r.left + "," + r.top + "," + r.width() + "," + r.height() + "]");
                if (v.isClickable())
                        out.write(",\"clickable\":true");
                if (v.isFocusable())
                        out.write(",\"focusable\":true");
                if (v instanceof ViewGroup) {
                        ViewGroup g = (ViewGroup) v;
                        if (g.getChildCount() > 0) {
                                out.write(",\"children\":[");
                                for (int i = 0; i < g.getChildCount(); i++) {
                                        if (i > 0)
                                                out.write(",");
                                        writeNode(g.getChildAt(i), out);
                                }
                                out.write("]");
                        }
                }
                out.write("}");
        }

        private static String resourceIdOf(View v) {
                int id = v.getId();
                if (id == View.NO_ID || v.getContext() == null)
                        return null;
                try {
                        String pkg = v.getContext().getResources().getResourcePackageName(id);
                        String entry = v.getContext().getResources().getResourceEntryName(id);
                        return pkg + ":id/" + entry;
                } catch (Throwable e) {
                        return null;
                }
        }

        private static void doTap(int x, int y, StringWriter out) {
                View root = activeRoot();
                if (root == null) {
                        out.write("{\"ok\":false,\"error\":\"tap: no window is open\"}");
                        return;
                }
                long now = System.currentTimeMillis();
                MotionEvent down = new MotionEvent(InputDevice.SOURCE_TOUCHSCREEN, MotionEvent.ACTION_DOWN, now, x, y, x, y);
                MotionEvent up = new MotionEvent(InputDevice.SOURCE_TOUCHSCREEN, MotionEvent.ACTION_UP, now + 50, x, y, x, y);
                root.dispatchTouchEvent(down);
                root.dispatchTouchEvent(up);
                focused = findTextViewAt(root, x, y);
                out.write("{\"ok\":true}");
        }

        private static TextView findTextViewAt(View v, int x, int y) {
                Rect r = new Rect();
                if (!v.getGlobalVisibleRect(r) || !r.contains(x, y))
                        return null;
                if (v instanceof TextView && v.isFocusable())
                        return (TextView) v;
                if (v instanceof ViewGroup) {
                        ViewGroup g = (ViewGroup) v;
                        for (int i = g.getChildCount() - 1; i >= 0; i--) {
                                TextView hit = findTextViewAt(g.getChildAt(i), x, y);
                                if (hit != null)
                                        return hit;
                        }
                }
                return null;
        }

        private static void doSwipe(int x1, int y1, int x2, int y2, int ms, StringWriter out) {
                View root = activeRoot();
                if (root == null) {
                        out.write("{\"ok\":false,\"error\":\"swipe: no window is open\"}");
                        return;
                }
                if (ms < 0 || ms > 60000) {
                        out.write("{\"ok\":false,\"error\":\"swipe: duration out of range\"}");
                        return;
                }
                long now = System.currentTimeMillis();
                int steps = 6;
                root.dispatchTouchEvent(new MotionEvent(InputDevice.SOURCE_TOUCHSCREEN, MotionEvent.ACTION_DOWN, now, x1, y1, x1, y1));
                for (int i = 1; i < steps; i++) {
                        float f = (float) i / steps;
                        int x = (int) (x1 + (x2 - x1) * f);
                        int y = (int) (y1 + (y2 - y1) * f);
                        root.dispatchTouchEvent(new MotionEvent(InputDevice.SOURCE_TOUCHSCREEN, MotionEvent.ACTION_MOVE, now + (long) (ms * f), x, y, x, y));
                        try { Thread.sleep(ms / steps); } catch (InterruptedException ignored) {}
                }
                root.dispatchTouchEvent(new MotionEvent(InputDevice.SOURCE_TOUCHSCREEN, MotionEvent.ACTION_UP, now + ms, x2, y2, x2, y2));
                focused = null;
                out.write("{\"ok\":true}");
        }

        private static void doType(String text, StringWriter out) {
                TextView tv = focused;
                if (tv == null) {
                        out.write("{\"ok\":false,\"error\":\"type: no focused text field; tap the field first\"}");
                        return;
                }
                if (text == null || text.isEmpty()) {
                        out.write("{\"ok\":false,\"error\":\"type: text is empty\"}");
                        return;
                }
                CharSequence old = tv.getText();
                tv.setText(old == null ? text : old.toString() + text);
                if (tv instanceof EditText)
                        tv.requestFocus();
                out.write("{\"ok\":true}");
        }

        private static void doKey(int code, StringWriter out) {
                if (code < 0 || code > 65535) {
                        out.write("{\"ok\":false,\"error\":\"key: keycode out of range\"}");
                        return;
                }
                if (code == KeyEvent.KEYCODE_BACK) {
                        Activity a = topActivity();
                        if (a == null) {
                                out.write("{\"ok\":false,\"error\":\"key: no activity is open\"}");
                                return;
                        }
                        a.onBackPressed();
                        focused = null;
                        out.write("{\"ok\":true}");
                        return;
                }
                View root = activeRoot();
                if (root == null) {
                        out.write("{\"ok\":false,\"error\":\"key: no window is open\"}");
                        return;
                }
                root.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_DOWN, code));
                root.dispatchKeyEvent(new KeyEvent(KeyEvent.ACTION_UP, code));
                out.write("{\"ok\":true}");
        }

        private static void doScreenshot(StringWriter out) {
                try {
                        // ImageMagick's `import` is resolved on the launcher's PATH by
                        // default; the driver pins the absolute path it resolved at
                        // launch into AGENTDROID_IMPORT, so minimal hosts and sandboxes
                        // (where only the CLI's PATH can see the binary) still work.
                        String bin = System.getenv("AGENTDROID_IMPORT");
                        if (bin == null || bin.isEmpty())
                                bin = "import";
                        Process p = Runtime.getRuntime().exec(new String[] {bin, "-window", "root", "png:-"});
                        java.io.ByteArrayOutputStream png = new java.io.ByteArrayOutputStream();
                        java.io.InputStream is = p.getInputStream();
                        byte[] buf = new byte[8192];
                        int n;
                        while ((n = is.read(buf)) > 0)
                                png.write(buf, 0, n);
                        // Bound the wait and destroy on failure: draining only
                        // stdout used to leave a full stderr pipe able to wedge
                        // the job, and the child was never reaped.
                        if (!p.waitFor(15, TimeUnit.SECONDS) || png.size() == 0 || p.exitValue() != 0) {
                                p.destroyForcibly();
                                out.write("{\"ok\":false,\"error\":\"screenshot: no frame captured from the display\"}");
                                return;
                        }
                        out.write("{\"ok\":true,\"png\":\"" + Base64.getEncoder().encodeToString(png.toByteArray()) + "\"}");
                } catch (Throwable e) {
                        out.write("{\"ok\":false,\"error\":\"screenshot: " + Json.escape(String.valueOf(e)) + "\"}");
                }
        }

        /* ---------- minimal JSON: the hook's wire needs only this ---------- */

        static final class Json {
                private final String s;
                private int i;

                private Json(String s) { this.s = s; }

                static Json parse(String s) {
                        Json j = new Json(s);
                        j.ws();
                        if (j.i >= j.s.length() || j.s.charAt(j.i) != '{')
                                throw new IllegalArgumentException("not a json object");
                        return j;
                }

                private void ws() { while (i < s.length() && Character.isWhitespace(s.charAt(i))) i++; }

                String optString(String key) { return optString(key, ""); }

                String optString(String key, String def) {
                        String v = rawString(key);
                        return v == null ? def : unescape(v);
                }

                int optInt(String key) { return optInt(key, 0); }

                int optInt(String key, int def) {
                        String v = rawString(key);
                        if (v == null) return def;
                        try { return Integer.parseInt(v.trim()); } catch (NumberFormatException e) { return def; }
                }

                private String rawString(String key) {
                        String needle = "\"" + key + "\"";
                        int k = s.indexOf(needle);
                        if (k < 0) return null;
                        k = s.indexOf(':', k + needle.length());
                        if (k < 0) return null;
                        k++;
                        wsAt(k);
                        if (k >= s.length()) return null;
                        char c = s.charAt(k);
                        if (c == '\"') {
                                int end = s.indexOf('\"', k + 1);
                                return (end < 0) ? null : s.substring(k + 1, end);
                        }
                        int end = k;
                        while (end < s.length() && ",}] \t\r\n".indexOf(s.charAt(end)) < 0) end++;
                        return s.substring(k, end);
                }

                private void wsAt(int pos) { while (pos < s.length() && Character.isWhitespace(s.charAt(pos))) pos++; }

                private static String unescape(String in) {
                        if (in.indexOf('\\') < 0) return in;
                        StringBuilder b = new StringBuilder(in.length());
                        for (int k = 0; k < in.length(); k++) {
                                char c = in.charAt(k);
                                if (c == '\\' && k + 1 < in.length()) {
                                        k++;
                                        switch (in.charAt(k)) {
                                        case 'n': b.append('\n'); break;
                                        case 'r': b.append('\r'); break;
                                        case 't': b.append('\t'); break;
                                        case 'b': b.append('\b'); break;
                                        case 'f': b.append('\f'); break;
                                        case '"': b.append('"'); break;
                                        case '\\': b.append('\\'); break;
                                        case '/': b.append('/'); break;
                                        case 'u':
                                                if (k + 4 < in.length()) {
                                                        b.append((char) Integer.parseInt(in.substring(k + 1, k + 5), 16));
                                                        k += 4;
                                                }
                                                break;
                                        default: b.append(in.charAt(k));
                                        }
                                } else {
                                        b.append(c);
                                }
                        }
                        return b.toString();
                }

                static String escape(String in) {
                        StringBuilder b = new StringBuilder(in.length() + 8);
                        for (int k = 0; k < in.length(); k++) {
                                char c = in.charAt(k);
                                switch (c) {
                                case '"': b.append("\\\""); break;
                                case '\\': b.append("\\\\"); break;
                                case '\n': b.append("\\n"); break;
                                case '\r': b.append("\\r"); break;
                                case '\t': b.append("\\t"); break;
                                default:
                                        if (c < 0x20)
                                                b.append(String.format("\\u%04x", (int) c));
                                        else
                                                b.append(c);
                                }
                        }
                        return b.toString();
                }
        }
}
