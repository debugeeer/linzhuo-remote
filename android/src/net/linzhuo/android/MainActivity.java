package net.linzhuo.android;

import android.app.Activity;
import android.content.*;
import android.media.projection.MediaProjectionConfig;
import android.media.projection.MediaProjectionManager;
import android.net.*;
import android.os.*;
import android.provider.Settings;
import android.view.WindowInsets;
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
    private WebView view;
    private WebMessagePort port;
    private boolean requesting, allowInput;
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
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
            layout.setOnApplyWindowInsetsListener((v, insets) -> {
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
            if (req.has("action")) {
                hostAction(req.getString("action"), req.optBoolean("allowInput"), req.optString("requestId"));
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
                    runOnUiThread(() -> reply(sender, id, 502, json("error", "手机无法连接被控电脑，请检查配对链接和局域网。").toString()));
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
                    if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(android.Manifest.permission.POST_NOTIFICATIONS)
                        != android.content.pm.PackageManager.PERMISSION_GRANTED
                        && !getPreferences(MODE_PRIVATE).getBoolean("askedNotifications", false)) {
                        getPreferences(MODE_PRIVATE).edit().putBoolean("askedNotifications", true).apply();
                        requestPermissions(new String[]{android.Manifest.permission.POST_NOTIFICATIONS}, SHARE_NOTIFICATION);
                    } else requestCapture();
                    break;
                case "stop":
                    requesting = false;
                    stopService(new Intent(this, PhoneShareService.class));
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
        if (result == RESULT_OK && token != null) {
            try {
                PhoneShareService.launch(this, token, allowInput);
            } catch (RuntimeException e) { notice = "系统未允许启动屏幕共享。"; }
        } else notice = "已取消屏幕共享授权。";
        sendHostState();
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
    @Override protected void onResume() {
        super.onResume();
        nearby.setListener(refresh);
        PhoneShareService.listener = refresh;
        view.onResume();
        sendHostState();
    }
    @Override protected void onPause() {
        nearby.setListener(null);
        if (PhoneShareService.listener == refresh) PhoneShareService.listener = null;
        view.onPause();
        super.onPause();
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
