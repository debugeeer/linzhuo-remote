package net.linzhuo.android;

import android.app.Activity;
import android.app.PictureInPictureParams;
import android.content.*;
import android.content.pm.ActivityInfo;
import android.content.pm.PackageManager;
import android.content.res.Configuration;
import android.media.projection.MediaProjectionConfig;
import android.media.projection.MediaProjectionManager;
import android.net.*;
import android.os.*;
import android.provider.Settings;
import android.util.Rational;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.webkit.*;
import android.widget.FrameLayout;
import org.json.*;
import java.io.*;
import java.util.*;
import java.util.concurrent.*;

public final class MainActivity extends Activity {
    private static final String ORIGIN = "https://appassets.androidplatform.net";
    private static final String PAGE = ORIGIN + "/index.html";
    private static final int CAPTURE = 10;
    private static final int SHARE_NOTIFICATION = 11;
    private final ExecutorService signals = Executors.newFixedThreadPool(2);
    private boolean checkingProxy;
    private final Map<Integer, NearbyClient> nearbyRequests = new HashMap<>();
    private NearbyDiscovery nearby;
    private FrameLayout rootLayout;
    private WebView view;
    private WebMessagePort port;
    private boolean requesting, allowInput;
    private boolean remotePipActive;
    private int remoteVideoWidth, remoteVideoHeight;
    private boolean enteringPip;
    private String notice = "";
    private final Runnable refresh = () -> sendHostState();

    @Override public void onCreate(Bundle saved) {
        super.onCreate(saved);
        nearby = NearbyDiscovery.get(this);
        if (saved != null) {
            requesting = saved.getBoolean("requesting");
            allowInput = saved.getBoolean("allowInput");
        }
        FrameLayout layout = new FrameLayout(this);
        rootLayout = layout;
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
            layout.setOnApplyWindowInsetsListener((v, insets) -> {
                if (isInPictureInPictureMode()) {
                    v.setPadding(0, 0, 0, 0);
                    return insets;
                }
                android.graphics.Insets pad = insets.getInsets(WindowInsets.Type.systemBars()
                    | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                v.setPadding(pad.left, pad.top, pad.right, pad.bottom);
                return insets;
            });
        }
        view = new WebView(this);
        boolean debuggable = (getApplicationInfo().flags & android.content.pm.ApplicationInfo.FLAG_DEBUGGABLE) != 0;
        WebView.setWebContentsDebuggingEnabled(debuggable);
        layout.addView(view);
        setContentView(layout);
        WebSettings settings = view.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setAllowContentAccess(false);
        settings.setAllowFileAccess(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setMediaPlaybackRequiresUserGesture(false);
        view.setWebViewClient(new WebViewClient() {
            @Override public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) { return true; }
            @Override public WebResourceResponse shouldInterceptRequest(WebView v, WebResourceRequest req) {
                return asset(req);
            }
            @Override public void onPageFinished(WebView v, String url) {
                if (!PAGE.equals(url) || !PAGE.equals(v.getUrl())) return;
                cancelNearbyRequests();
                updateRemotePipState(false, 0, 0);
                if (port != null) port.close();
                WebMessagePort[] pair = v.createWebMessageChannel();
                port = pair[0];
                port.setWebMessageCallback(new WebMessagePort.WebMessageCallback() {
                    @Override public void onMessage(WebMessagePort sender, WebMessage message) {
                        if (sender == port) receive(sender, message.getData());
                    }
                });
                v.postWebMessage(new WebMessage("linzhuo-native", new WebMessagePort[]{pair[1]}), Uri.parse(ORIGIN));
                sendHostState();
                sendPipMode(isInPictureInPictureMode());
            }
        });
        view.loadUrl(PAGE);
        if (Build.VERSION.SDK_INT >= 33) {
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(
                android.window.OnBackInvokedDispatcher.PRIORITY_DEFAULT, this::onBackPressed);
        }
    }

    private WebResourceResponse asset(WebResourceRequest request) {
        Uri uri = request.getUrl();
        String path = uri.getEncodedPath();
        if (ORIGIN.equals(uri.getScheme() + "://" + uri.getEncodedAuthority()) && "GET".equals(request.getMethod())
                && path != null && path.matches("/(?:brand/)?[A-Za-z0-9_-]+\\.[A-Za-z0-9]+")) {
            String mime = path.endsWith(".js") ? "text/javascript" : path.endsWith(".css") ? "text/css"
                : path.endsWith(".html") ? "text/html" : path.endsWith(".png") ? "image/png"
                : path.endsWith(".ttf") ? "font/ttf" : "text/plain";
            try {
                Map<String,String> headers = new HashMap<>();
                headers.put("Content-Security-Policy", "default-src 'self'; media-src 'self' blob:; img-src 'self' data:; object-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'");
                headers.put("X-Content-Type-Options", "nosniff");
                headers.put("Cache-Control", "no-store");
                return new WebResourceResponse(mime, mime.startsWith("text/") ? "utf-8" : null, 200, "OK",
                    headers, getAssets().open(path.substring(1)));
            } catch (IOException ignored) { }
        }
        return new WebResourceResponse("text/plain", "utf-8", 404, "Not Found", null, new ByteArrayInputStream(new byte[0]));
    }

    static JSONObject json(Object... fields) {
        JSONObject obj = new JSONObject();
        try {
            for (int i = 0; i < fields.length; i += 2) obj.put((String)fields[i], fields[i+1]);
        } catch (JSONException e) { throw new IllegalArgumentException(e); }
        return obj;
    }

    private void receive(WebMessagePort sender, String data) {
        if (data == null || data.length() > 256 * 1024) return;
        try {
            JSONObject req = new JSONObject(data);
            if (req.has("cancelNearby")) {
                NearbyClient client = nearbyRequests.remove(req.getInt("cancelNearby"));
                if (client != null) client.cancel();
                return;
            }
            if (req.has("pip")) {
                JSONObject pip = req.optJSONObject("pip");
                if (pip != null) {
                    updateRemotePipState(
                        pip.optBoolean("active", false),
                        pip.optInt("width", 0),
                        pip.optInt("height", 0));
                }
                return;
            }
            if (req.has("action")) {
                hostAction(req.getString("action"), req.optBoolean("allowInput"), req.optString("requestId"));
                return;
            }
            if (req.has("ui")) {
                uiAction(sender, req.getString("ui"), req);
                return;
            }
            int id = req.getInt("id");
            String path = req.getString("path"), body = req.getString("body");
            if ("/api/phone/relay".equals(path) || "/api/phone/relay/wifi".equals(path)) {
                try {
                    if ("/api/phone/relay/wifi".equals(path)) {
                        startActivity(new Intent(Settings.ACTION_WIFI_SETTINGS));
                    }
                    reply(sender, id, 200, WifiProxy.status(getSystemService(ConnectivityManager.class)).toString());
                } catch (RuntimeException unavailable) {
                    reply(sender, id, 409, json("error", "无法读取或打开网络设置，请在系统设置中检查当前 Wi-Fi。").toString());
                }
                return;
            }
            if ("/api/phone/relay/test".equals(path)) {
                if (checkingProxy || body.length() > 512) {
                    reply(sender, id, 409, json("error", "请等待当前检查完成，并核对代理信息。").toString());
                    return;
                }
                checkingProxy = true;
                ConnectivityManager cm = getSystemService(ConnectivityManager.class);
                signals.execute(() -> {
                    PeerSignaling.Result result = WifiProxy.test(cm, nearby, body);
                    runOnUiThread(() -> {
                        checkingProxy = false;
                        reply(sender, id, result.status, result.body);
                    });
                });
                return;
            }
            if ("/api/host/status".equals(path)) {
                reply(sender, id, 200, json("available", true, "state", "idle", "devices", nearby.devices(),
                    "discoveryError", nearby.error()).toString());
                return;
            }
            if ("/api/host/request".equals(path)) {
                NearbyDiscovery.Device device = nearby.find(new JSONObject(body).getString("id"));
                if (device == null || !nearbyRequests.isEmpty()) {
                    reply(sender, id, 409, json("error", device == null ? "设备已离线，请刷新附近设备。" : "已有连接请求正在进行。").toString());
                    return;
                }
                NearbyClient client = new NearbyClient();
                nearbyRequests.put(id, client);
                String name = deviceName(this);
                signals.execute(() -> {
                    PeerSignaling.Result result;
                    try { result = client.request(device.ip, device.port, device.id, name); }
                    catch (Exception e) { result = PeerSignaling.error(502, "无法向附近设备请求连接。"); }
                    final PeerSignaling.Result response = result;
                    runOnUiThread(() -> {
                        if (nearbyRequests.remove(id, client)) reply(sender, id, response.status, response.body);
                    });
                });
                return;
            }
            if ("/api/link".equals(path)) {
                ConnectivityManager cm = getSystemService(ConnectivityManager.class);
                NetworkCapabilities caps = cm.getNetworkCapabilities(cm.getActiveNetwork());
                String link = caps != null && caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ? "wifi" : "";
                reply(sender, id, 200, json("link", link).toString());
                return;
            }
            signals.execute(() -> {
                try {
                    PeerSignaling.Result res = PeerSignaling.post(path, body);
                    runOnUiThread(() -> reply(sender, id, res.status, res.body));
                } catch (Exception e) {
                    runOnUiThread(() -> reply(sender, id, 502, json("error", "无法连接被控设备，请检查配对链接和局域网。").toString()));
                }
            });
        } catch (JSONException ignored) { }
    }

    private void reply(WebMessagePort sender, int id, int status, String body) {
        if (sender == port) port.postMessage(new WebMessage(json("id",id,"status",status,"body",body).toString()));
    }

    static String deviceName(Context context) {
        String name = Settings.Global.getString(context.getContentResolver(), "device_name");
        if (name == null || name.trim().isEmpty()) name = Build.MODEL;
        if (name == null || name.trim().isEmpty()) return "Android 手机";
        StringBuilder clean = new StringBuilder();
        name.trim().codePoints().filter(c -> !Character.isISOControl(c) && Character.getType(c) != Character.FORMAT
            && Character.getType(c) != Character.SURROGATE).limit(64).forEach(clean::appendCodePoint);
        String result = NearbyDiscovery.cleanName(clean.toString());
        return result == null ? "Android 手机" : result;
    }

    private void cancelNearbyRequests() {
        for (NearbyClient client : nearbyRequests.values()) client.cancel();
        nearbyRequests.clear();
    }

    private void uiAction(WebMessagePort sender, String action, JSONObject req) {
        switch (action) {
            case "keepScreenOn": {
                boolean active = req.optBoolean("active", false);
                runOnUiThread(() -> {
                    if (active) getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                    else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                });
                break;
            }
            case "orientation": {
                String mode = req.optString("mode", "auto");
                int target = "landscape".equals(mode) ? ActivityInfo.SCREEN_ORIENTATION_SENSOR_LANDSCAPE
                    : "portrait".equals(mode) ? ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
                    : ActivityInfo.SCREEN_ORIENTATION_UNSPECIFIED;
                runOnUiThread(() -> setRequestedOrientation(target));
                break;
            }
            case "writeClipboard": {
                String text = req.optString("text", "");
                int id = req.optInt("id", 0);
                if (id <= 0) break;
                boolean written = false;
                try {
                    ClipboardManager cm = getSystemService(ClipboardManager.class);
                    if (cm != null && text.length() <= 64 * 1024) {
                        cm.setPrimaryClip(ClipData.newPlainText("邻桌剪贴板", text));
                        written = true;
                    }
                } catch (RuntimeException denied) { /* The user can still copy from the input field. */ }
                reply(sender, id, written ? 204 : 403, "");
                break;
            }
        }
    }

    private void hostAction(String action, boolean input, String requestId) {
        if (!"status".equals(action)) notice = "";
        try {
            switch (action) {
                case "approve":
                case "reject":
                    if (!PhoneShareService.decide(requestId, "approve".equals(action))) notice = "这个连接请求已结束。";
                    break;
                case "start":
                    if (requesting || PhoneShareService.active()) break;
                    if (input && !AndroidInputService.isAvailable()) {
                        notice = "请先在系统无障碍设置启用「邻桌远程操作」。"; break;
                    }
                    requesting = true;
                    allowInput = input;
                    syncPipParams();
                    if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS)
                        != android.content.pm.PackageManager.PERMISSION_GRANTED
                        && !getPreferences(MODE_PRIVATE).getBoolean("askedNotifications", false)) {
                        getPreferences(MODE_PRIVATE).edit().putBoolean("askedNotifications", true).apply();
                        requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS}, SHARE_NOTIFICATION);
                    } else requestCapture();
                    break;
                case "stop":
                    requesting = false;
                    syncPipParams();
                    stopService(new Intent(this, PhoneShareService.class));
                    break;
                case "viewOnly":
                    PhoneShareService.revokeControl();
                    break;
                case "accessibility":
                    startActivity(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS));
                    break;
                case "copy":
                    String invite = PhoneShareService.invite();
                    if (!invite.isEmpty()) {
                        ClipData clip = ClipData.newPlainText("邻桌配对", invite);
                        PersistableBundle flags = new PersistableBundle();
                        flags.putBoolean("android.content.extra.IS_SENSITIVE", true);
                        clip.getDescription().setExtras(flags);
                        getSystemService(ClipboardManager.class).setPrimaryClip(clip);
                        notice = "手机配对链接已复制。";
                    }
                    break;
            }
        } catch (RuntimeException e) {
            requesting = false;
            syncPipParams();
            notice = "无法打开系统授权或启动共享，请重新打开邻桌。";
        }
        sendHostState();
    }

    private void requestCapture() {
        MediaProjectionManager manager = getSystemService(MediaProjectionManager.class);
        Intent prompt = Build.VERSION.SDK_INT >= 34
            ? manager.createScreenCaptureIntent(MediaProjectionConfig.createConfigForDefaultDisplay())
            : manager.createScreenCaptureIntent();
        startActivityForResult(prompt, CAPTURE);
    }
    @Override public void onRequestPermissionsResult(int request, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(request, permissions, results);
        if (request == SHARE_NOTIFICATION && requesting) requestCapture();
    }

    @Override protected void onActivityResult(int request, int result, Intent token) {
        super.onActivityResult(request, result, token);
        if (request != CAPTURE || !requesting) return;
        requesting = false;
        syncPipParams();
        if (result == RESULT_OK && token != null) {
            try {
                PhoneShareService.launch(this, token, allowInput);
            } catch (RuntimeException e) { notice = "系统未允许启动屏幕共享。"; }
        } else notice = "已取消屏幕共享授权。";
        sendHostState();
    }

    private boolean supportsPip() {
        return getPackageManager().hasSystemFeature(PackageManager.FEATURE_PICTURE_IN_PICTURE);
    }

    private PictureInPictureParams buildPipParams() {
        int[] ratio = PipHelper.clampAspectRatio(remoteVideoWidth, remoteVideoHeight);
        PictureInPictureParams.Builder builder = new PictureInPictureParams.Builder()
            .setAspectRatio(new Rational(ratio[0], ratio[1]));
        if (Build.VERSION.SDK_INT >= 31) {
            builder.setAutoEnterEnabled(PipHelper.shouldEnterPip(remotePipActive, requesting));
            builder.setSeamlessResizeEnabled(true);
        }
        return builder.build();
    }

    private void syncPipParams() {
        if (!supportsPip() || isFinishing() || isDestroyed()) return;
        try {
            setPictureInPictureParams(buildPipParams());
        } catch (IllegalStateException | IllegalArgumentException ignored) { }
    }

    private void updateRemotePipState(boolean active, int width, int height) {
        remotePipActive = active;
        remoteVideoWidth = active ? Math.max(0, width) : 0;
        remoteVideoHeight = active ? Math.max(0, height) : 0;
        syncPipParams();
    }

    private void sendPipMode(boolean inPip) {
        if (port == null) return;
        port.postMessage(new WebMessage(json("pip", inPip).toString()));
    }

    @Override protected void onUserLeaveHint() {
        super.onUserLeaveHint();
        if (!PipHelper.shouldEnterPip(remotePipActive, requesting)
                || isInPictureInPictureMode() || !supportsPip()) {
            return;
        }
        try {
            enteringPip = true;
            if (!enterPictureInPictureMode(buildPipParams())) {
                enteringPip = false;
            }
        } catch (IllegalStateException | IllegalArgumentException ignored) {
            enteringPip = false;
        }
    }

    @Override public void onPictureInPictureModeChanged(boolean isInPictureInPictureMode, Configuration newConfig) {
        super.onPictureInPictureModeChanged(isInPictureInPictureMode, newConfig);
        enteringPip = false;
        if (rootLayout != null) {
            if (isInPictureInPictureMode) {
                rootLayout.setPadding(0, 0, 0, 0);
            } else {
                rootLayout.requestApplyInsets();
            }
        }
        sendPipMode(isInPictureInPictureMode);
    }

    private void sendHostState() {
        if (port == null) return;
        JSONObject state = PhoneShareService.state(requesting, notice);
        port.postMessage(new WebMessage(json("host", state).toString()));
        notice = "";
    }
    @Override protected void onSaveInstanceState(Bundle state) {
        super.onSaveInstanceState(state);
        state.putBoolean("requesting", requesting);
        state.putBoolean("allowInput", allowInput);
    }
    @Override protected void onStart() {
        super.onStart();
        view.onResume();
    }
    @Override protected void onResume() {
        super.onResume();
        enteringPip = false;
        nearby.setListener(refresh);
        PhoneShareService.listener = refresh;
        view.onResume();
        sendHostState();
        sendPipMode(isInPictureInPictureMode());
        syncPipParams();
    }
    @Override protected void onPause() {
        nearby.setListener(null);
        if (PhoneShareService.listener == refresh) PhoneShareService.listener = null;
        // Keep WebView rendering active while visible in Picture-in-Picture;
        // playback pauses in onStop() once the PiP window is dismissed or hidden.
        if (!isInPictureInPictureMode() && !enteringPip) {
            view.onPause();
        }
        super.onPause();
    }
    @Override protected void onStop() {
        enteringPip = false;
        view.onPause();
        super.onStop();
    }
    @Override public void onBackPressed() {
        view.evaluateJavascript("Boolean(window.linzhuoAndroidBack && window.linzhuoAndroidBack())",
            handled -> { if (!"true".equals(handled) && !isFinishing()) finish(); });
    }
    @Override protected void onDestroy() {
        cancelNearbyRequests();
        if (PhoneShareService.listener == refresh) PhoneShareService.listener = null;
        if (port != null) port.close();
        port = null;
        signals.shutdown();
        ((FrameLayout)view.getParent()).removeView(view);
        view.destroy();
        super.onDestroy();
    }
}
