package net.linzhuo.android;

import android.app.*;
import android.content.*;
import android.content.pm.ServiceInfo;
import android.net.*;
import android.os.*;
import org.json.JSONObject;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.util.concurrent.*;

public final class PhoneShareService extends Service {
    private static final String CHANNEL = "screen-share";
    private static final String STOP = "net.linzhuo.android.STOP";
    private static final ExecutorService lifecycle = Executors.newSingleThreadExecutor();
    // Application state and listener are confined to the main thread.
    static Runnable listener;
    private static PhoneShareService instance;
    private static boolean starting, input;
    private static String link = "", status = "";
    private final Handler main = new Handler(Looper.getMainLooper());
    private volatile boolean stopped;
    private boolean started, controlRevoked;
    private PhoneControl control;
    private volatile AndroidHostServer server;
    private volatile PhoneRtc rtc;

    static void launch(Context context, Intent grant, boolean allowInput) {
        if (active()) return;
        context.startForegroundService(new Intent(context, PhoneShareService.class)
            .putExtra("grant", grant).putExtra("input", allowInput));
        starting = true;
        status = "正在准备手机屏幕共享…";
        notifyUi();
    }
    static boolean active() { return starting || !link.isEmpty(); }
    static String invite() { return link; }
    static boolean decide(String id, boolean allow) {
        AndroidHostServer host = instance == null || instance.stopped ? null : instance.server;
        return host != null && host.approve(id, allow);
    }
    static JSONObject state(boolean requesting, String notice) {
        AndroidHostServer host = instance == null || instance.stopped ? null : instance.server;
        String message = status;
        if (host != null && instance.controlRevoked) message += " 要重新允许操作，请停止后重新开启共享。";
        return MainActivity.json("sharing", !link.isEmpty(), "pending", starting || requesting,
            "pendingRequest", host == null ? null : host.pendingRequest(),
            "controlRequested", instance != null && instance.control != null && instance.control.requested() && AndroidInputService.isAvailable(),
            "inputEnabled", input && AndroidInputService.isAvailable(), "accessibility", AndroidInputService.isAvailable(),
            "invite", link, "message", notice.isEmpty() ? message : notice);
    }
    private static void notifyUi() { if (listener != null) listener.run(); }
    static void revokeControl() {
        if (instance != null && instance.control != null && instance.control.requested()) {
            instance.control.revoke();
            instance.controlRevoked = true;
            AndroidInputService.setSessionEnabled(false);
            if (instance.rtc != null) instance.rtc.refreshInput();
            status = "本次共享已改为仅观看。";
        }
        input = false;
        notifyUi();
    }
    private final BroadcastReceiver screenOff = new BroadcastReceiver() {
        @Override public void onReceive(Context ctx, Intent intent) { finishShare("手机已锁屏或熄屏，共享已停止。"); }
    };
    @Override public void onCreate() {
        super.onCreate();
        instance = this;
        registerReceiver(screenOff, new IntentFilter(Intent.ACTION_SCREEN_OFF));
        getSystemService(NotificationManager.class).createNotificationChannel(
            new NotificationChannel(CHANNEL, "手机屏幕共享", NotificationManager.IMPORTANCE_LOW));
    }
    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent == null || STOP.equals(intent.getAction())) {
            finishShare("已停止手机屏幕共享。");
            return START_NOT_STICKY;
        }
        if (started) return START_NOT_STICKY;
        started = true;
        Intent grant = intent.getParcelableExtra("grant");
        control = new PhoneControl(intent.getBooleanExtra("input", false) && AndroidInputService.isAvailable());
        try {
            if (grant == null) throw new IllegalStateException("需要重新授权屏幕共享。");
            startForeground(1, notification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION);
            String ip = localAddress();
            lifecycle.execute(() -> startSharing(grant, ip));
        } catch (RuntimeException e) { finishShare(e.getMessage()); }
        return START_NOT_STICKY;
    }
    private String localAddress() {
        ConnectivityManager cm = getSystemService(ConnectivityManager.class);
        for (Network network : cm.getAllNetworks()) {
            NetworkCapabilities caps = cm.getNetworkCapabilities(network);
            if (caps == null || caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) || !(caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
                || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))) continue;
            LinkProperties props = cm.getLinkProperties(network);
            if (props == null) continue;
            for (LinkAddress addr : props.getLinkAddresses()) {
                InetAddress ip = addr.getAddress();
                if (ip instanceof Inet4Address && (ip.isSiteLocalAddress() || ip.isLinkLocalAddress())) return ip.getHostAddress();
            }
        }
        throw new IllegalStateException("请先连接到与对方设备互通的 Wi-Fi，再开启共享。");
    }
    private void startSharing(Intent grant, String address) {
        if (stopped) return;
        try {
            rtc = new PhoneRtc(this, address, control, new PhoneRtc.Events() {
                public void approvalChanged() {
                    main.post(() -> {
                        if (stopped) return;
                        getSystemService(NotificationManager.class).notify(1, notification());
                        notifyUi();
                    });
                }
                public void stopped(String why) { main.post(() -> finishShare(why)); }
                public void disconnected(String id) {
                    AndroidHostServer host = server;
                    if (host != null) host.closeSession(id);
                }
                public void state(String message, boolean canControl) {
                    main.post(() -> {
                        if (stopped) return;
                        if (canControl && !control.requested()) return;
                        status = message;
                        input = canControl && control.requested();
                        notifyUi();
                    });
                }
            });
            rtc.start(grant);
            if (stopped) return;
            AndroidHostServer host = AndroidHostServer.start(address, rtc);
            server = host;
            String invite = host.invite();
            int port = Integer.parseInt(host.address().substring(host.address().lastIndexOf(':') + 1));
            main.post(() -> {
                if (stopped) return;
                NearbyDiscovery.get(this).advertise(MainActivity.deviceName(this), address, port, host.fingerprint(),
                    () -> finishShare("手机局域网地址已改变，请重新开启共享。"));
                starting = false;
                link = invite;
                input = control.requested() && AndroidInputService.isAvailable();
                status = "共享已开启，请在另一台手机或电脑的「附近设备」中选择这台手机。";
                notifyUi();
            });
        } catch (Exception | LinkageError error) {
            main.post(() -> finishShare("无法开启共享：" + detail(error)));
        }
    }
    static String detail(Throwable e) {
        while ((e instanceof ExecutionException || e instanceof CompletionException) && e.getCause() != null) e = e.getCause();
        return e.getMessage() == null ? e.getClass().getSimpleName() : e.getMessage();
    }
    private Notification notification() {
        AndroidHostServer host = server;
        JSONObject request = host == null ? null : host.pendingRequest();
        PendingIntent open = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
        PendingIntent stop = PendingIntent.getService(this, 1, new Intent(this, PhoneShareService.class).setAction(STOP),
            PendingIntent.FLAG_IMMUTABLE);
        return new Notification.Builder(this, CHANNEL).setSmallIcon(android.R.drawable.ic_menu_view)
            .setContentTitle(request == null ? "邻桌正在共享手机屏幕" : "有设备请求连接手机")
            .setContentText(request == null ? "点此返回邻桌，或停止共享。" : "点此在邻桌中查看请求并决定是否允许。")
            .setOngoing(true).setContentIntent(open).addAction(new Notification.Action.Builder(null, "停止共享", stop).build())
            .build();
    }
    private void finishShare(String why) {
        if (stopped) return;
        stopped = true;
        status = why == null ? "已停止手机屏幕共享。" : why;
        stopSelf();
    }
    @Override public void onDestroy() {
        if (!stopped) status = "已停止手机屏幕共享。";
        stopped = true;
        instance = null;
        NearbyDiscovery.get(this).stopAdvertising();
        if (rtc != null) rtc.revoke();
        link = "";
        starting = input = false;
        AndroidInputService.setSessionEnabled(false);
        unregisterReceiver(screenOff);
        stopForeground(STOP_FOREGROUND_REMOVE);
        notifyUi();
        lifecycle.execute(() -> {
            if (rtc != null) rtc.revoke();
            if (server != null) server.close();
            if (rtc != null) rtc.close();
        });
        super.onDestroy();
    }
    @Override public IBinder onBind(Intent intent) { return null; }
}
