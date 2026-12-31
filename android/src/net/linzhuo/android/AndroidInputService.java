package net.linzhuo.android;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.GestureDescription;
import android.app.KeyguardManager;
import android.content.Context;
import android.content.Intent;
import android.graphics.Path;
import android.graphics.Point;
import android.os.Handler;
import android.os.Looper;
import android.os.PowerManager;
import android.os.SystemClock;
import android.view.WindowManager;
import android.view.accessibility.AccessibilityEvent;

import org.json.JSONException;
import org.json.JSONObject;

/** Converts control-channel pointer events into gestures on the shared default display. */
public final class AndroidInputService extends AccessibilityService {
    private static AndroidInputService current;
    private static boolean sessionEnabled;
    private static long generation;
    private final Handler main = new Handler(Looper.getMainLooper());
    private Path drag;
    private final Point dragSize = new Point();
    private int dragPoints;
    private long dragStart;
    private boolean rightDown;

    public static synchronized boolean isAvailable() {
        return current != null;
    }

    /** The host grants this only for the authenticated session selected by the phone owner. */
    public static synchronized void setSessionEnabled(boolean allow) {
        generation++;
        sessionEnabled = allow && current != null;
        if (current != null) {
            AndroidInputService service = current;
            service.main.post(service::clearGesture);
        }
    }

    static synchronized void handleMessage(String json, int epoch, int width, int height) {
        if (!sessionEnabled || current == null || json == null || json.length() > 1024) return;
        AndroidInputService service = current;
        long expectedGeneration = generation;
        service.main.post(() -> {
            synchronized (AndroidInputService.class) {
                if (current != service || !sessionEnabled || generation != expectedGeneration) return;
                service.accept(json, epoch, width, height);
            }
        });
    }

    @Override protected void onServiceConnected() {
        super.onServiceConnected();
        synchronized (AndroidInputService.class) {
            current = this;
            setSessionEnabled(false);
        }
        if (PhoneShareService.listener != null) PhoneShareService.listener.run();
    }

    @Override public void onAccessibilityEvent(AccessibilityEvent event) {}

    @Override public void onInterrupt() {
        synchronized (AndroidInputService.class) {
            if (current != this) return;
            setSessionEnabled(false);
        }
        PhoneShareService.revokeControl();
    }

    private void detach() {
        synchronized (AndroidInputService.class) {
            if (current != this) return;
            sessionEnabled = false;
            generation++;
            current = null;
        }
        main.removeCallbacksAndMessages(null);
        clearGesture();
        PhoneShareService.revokeControl();
    }

    @Override public boolean onUnbind(Intent intent) {
        detach();
        return super.onUnbind(intent);
    }

    @Override public void onDestroy() {
        detach();
        super.onDestroy();
    }

    private void clearGesture() {
        drag = null;
        rightDown = false;
        dragPoints = 0;
    }

    private void accept(String json, int epoch, int width, int height) {
        KeyguardManager keyguard = getSystemService(KeyguardManager.class);
        PowerManager power = getSystemService(PowerManager.class);
        if (keyguard == null || keyguard.isKeyguardLocked() || power == null || !power.isInteractive()) {
            clearGesture();
            return;
        }
        try {
            JSONObject event = new JSONObject(json);
            String type = event.getString("type");
            if ("release".equals(type)) {
                clearGesture();
                return;
            }
            WindowManager windows = (WindowManager) getSystemService(Context.WINDOW_SERVICE);
            Point size = new Point();
            windows.getDefaultDisplay().getRealSize(size);
            if (size.x < 2 || size.y < 2 || !size.equals(width, height)) {
                clearGesture();
                return;
            }
            if ("key".equals(type)) {
                if (event.getBoolean("down") && !event.optBoolean("repeat")) {
                    String code = event.optString("code");
                    if ("Escape".equals(code) || "BrowserBack".equals(code)) navigate(GLOBAL_ACTION_BACK);
                    if ("Home".equals(code)) navigate(GLOBAL_ACTION_HOME);
                    if ("AppSwitch".equals(code)) navigate(GLOBAL_ACTION_RECENTS);
                }
                return;
            }
            if ("android-gesture".equals(type)) {
                AndroidGesture gesture = AndroidGesture.parse(event, epoch);
                if (gesture != null) dispatch(gesture, size);
                return;
            }
            double nx = event.getDouble("x"), ny = event.getDouble("y");
            if (!(nx >= 0 && nx <= 1 && ny >= 0 && ny <= 1)) return;
            float x = (float)(nx * (size.x - 1)), y = (float)(ny * (size.y - 1));
            if (drag != null && !size.equals(dragSize)) clearGesture();
            switch (type) {
                case "button":
                    button(event.getInt("button"), event.getBoolean("down"), x, y, size);
                    break;
                case "move":
                    if (drag != null && dragPoints < 256) {
                        drag.lineTo(x, y);
                        dragPoints++;
                    }
                    break;
                case "wheel":
                    wheel(event, x, y, size);
                    break;
            }
        } catch (JSONException ignored) {
            // Ignore malformed or unrelated data-channel messages.
        }
    }

    private void navigate(int action) {
        clearGesture();
        performGlobalAction(action);
    }

    private void button(int button, boolean down, float x, float y, Point size) {
        if (button == 2) {
            if (!down && rightDown) navigate(GLOBAL_ACTION_BACK);
            rightDown = down;
            return;
        }
        if (button != 0) return;
        if (down) {
            dragSize.set(size.x, size.y);
            drag = new Path();
            drag.moveTo(x, y);
            dragStart = SystemClock.uptimeMillis();
            dragPoints = 0;
        } else if (drag != null) {
            drag.lineTo(x, y);
            // Submit one complete stroke on release. Moves of one mouse drag stay in one Android gesture.
            dispatch(drag, Math.min(1200, Math.max(50, SystemClock.uptimeMillis() - dragStart)));
            clearGesture();
        }
    }

    private void wheel(JSONObject event, float x, float y, Point size) {
        if (drag != null) return;
        double dx = event.optDouble("deltaX", 0), dy = event.optDouble("deltaY", 0);
        if (!Double.isFinite(dx) || !Double.isFinite(dy) || (dx == 0 && dy == 0)) return;
        float endX = (float)Math.max(0, Math.min(size.x - 1, x - dx));
        float endY = (float)Math.max(0, Math.min(size.y - 1, y - dy));
        Path path = new Path();
        path.moveTo(x, y);
        path.lineTo(endX, endY);
        dispatch(path, 110);
    }

    private void dispatch(Path path, long duration) {
        GestureDescription gesture = new GestureDescription.Builder()
            .addStroke(new GestureDescription.StrokeDescription(path, 0, duration)).build();
        dispatchGesture(gesture, null, null);
    }

    private void dispatch(AndroidGesture gesture, Point size) {
        clearGesture();
        GestureDescription.Builder builder = new GestureDescription.Builder();
        for (int[] points : gesture.paths) {
            Path path = new Path();
            for (int i = 0; i < points.length; i += 2) {
                float x = points[i] * (size.x - 1) / 10000f;
                float y = points[i + 1] * (size.y - 1) / 10000f;
                if (i == 0) path.moveTo(x, y);
                else path.lineTo(x, y);
            }
            // Both fingers must be part of one dispatch or Android cancels the first stroke.
            builder.addStroke(new GestureDescription.StrokeDescription(path, 0, gesture.duration));
        }
        dispatchGesture(builder.build(), null, null);
    }
}
