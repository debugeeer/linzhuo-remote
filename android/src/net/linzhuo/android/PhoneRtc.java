package net.linzhuo.android;

import android.content.Context;
import android.content.Intent;
import android.graphics.Point;
import android.hardware.display.DisplayManager;
import android.media.projection.MediaProjection;
import android.os.*;
import android.view.Display;
import org.json.JSONObject;
import org.webrtc.*;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.util.*;
import java.util.concurrent.*;

/** Owns one consented screen capture and, at most, one authenticated viewer. */
final class PhoneRtc implements AndroidHostServer.Handler, DisplayManager.DisplayListener {
    interface Events {
        void approvalChanged();
        void stopped(String reason);
        void disconnected(String session);
        void state(String message, boolean input);
    }
    @Override public void approvalChanged() { events.approvalChanged(); }
    private final Context ctx;
    private final String address;
    private final Events events;
    private final DisplayManager displays;
    private final ScheduledExecutorService serial = Executors.newSingleThreadScheduledExecutor();
    private final PhoneControl control;
    private volatile boolean revoked;
    private int width, height;
    private EglBase egl;
    private PeerConnectionFactory factory;
    private SurfaceTextureHelper texture;
    private VideoSource source;
    private VideoTrack track;
    private ScreenCapturerAndroid capture;
    private Session current;

    PhoneRtc(Context ctx, String address, PhoneControl control, Events events) {
        this.ctx = ctx.getApplicationContext();
        this.address = address;
        this.events = events;
        displays = ctx.getSystemService(DisplayManager.class);
        this.control = control;
    }
    void start(Intent grant) throws Exception {
        serial.submit(() -> {
            PeerConnectionFactory.initialize(PeerConnectionFactory.InitializationOptions.builder(ctx).createInitializationOptions());
            egl = EglBase.create();
            factory = PeerConnectionFactory.builder()
                .setVideoEncoderFactory(new PhoneVideoEncoderFactory(egl.getEglBaseContext()))
                .setVideoDecoderFactory(new DefaultVideoDecoderFactory(egl.getEglBaseContext())).createPeerConnectionFactory();
            source = factory.createVideoSource(true);
            track = factory.createVideoTrack("phone-screen", source);
            texture = SurfaceTextureHelper.create("PhoneScreen", egl.getEglBaseContext());
            if (texture == null) throw new IllegalStateException("无法创建手机屏幕采集表面。");
            capture = new ScreenCapturerAndroid(grant, new MediaProjection.Callback() {
                @Override public void onStop() {
                    revoke();
                    events.stopped("系统已结束屏幕共享。");
                }
                @Override public void onCapturedContentResize(int w, int h) {
                    enqueue(() -> resize(w, h));
                }
                @Override public void onCapturedContentVisibilityChanged(boolean visible) {
                    enqueue(() -> {
                        control.setVisible(visible);
                        updateInput();
                    });
                }
            });
            capture.initialize(texture, ctx, source.getCapturerObserver());
            Point full = size();
            if (full.x < 2 || full.y < 2) throw new IllegalStateException("未找到手机主显示屏。");
            width = full.x;
            height = full.y;
            control.captureSize(width, height, Build.VERSION.SDK_INT < 34);
            capture.startCapture(width, height, 30);
            adapt();
            displays.registerDisplayListener(this, new Handler(Looper.getMainLooper()));
            return null;
        }).get();
    }
    private Point size() {
        Point p = new Point();
        Display d = displays.getDisplay(Display.DEFAULT_DISPLAY);
        if (d != null) d.getRealSize(p);
        return p;
    }
    private void adapt() {
        double ratio = Math.min(1.0, 1600.0 / Math.max(width, height));
        int w = Math.max(2, (int)(width * ratio) & ~1);
        int h = Math.max(2, (int)(height * ratio) & ~1);
        source.adaptOutputFormat(w, h, 30);
    }
    private void resize(int w, int h) {
        if (revoked) return;
        control.captureSize(w, h, true);
        boolean changed = w != width || h != height;
        if (changed && w >= 2 && h >= 2) {
            AndroidInputService.setSessionEnabled(false);
            width = w;
            height = h;
            capture.changeCaptureFormat(w, h, 30);
            adapt();
        }
        updateInput(changed);
    }
    @Override public void onDisplayChanged(int id) {
        if (id == Display.DEFAULT_DISPLAY) enqueue(() -> {
            Point p = size();
            if (Build.VERSION.SDK_INT < 34) resize(p.x, p.y);
            else updateInput();
        });
    }
    @Override public void onDisplayRemoved(int id) {
        if (id == Display.DEFAULT_DISPLAY) events.stopped("手机显示屏已断开，共享已停止。");
    }
    @Override public void onDisplayAdded(int id) {}

    private void enqueue(Runnable fn) {
        if (revoked) return;
        try { serial.execute(() -> { if (!revoked) fn.run(); }); }
        catch (RejectedExecutionException ignored) { }
    }
    @Override public String connect(String id, String offerJson) throws Exception {
        if (revoked) throw new IllegalStateException("手机屏幕共享已停止。");
        return serial.submit(() -> negotiate(id, new JSONObject(offerJson))).get();
    }
    private String negotiate(String id, JSONObject offer) throws Exception {
        if (revoked || current != null) throw new IllegalStateException("手机共享不可用或已有连接。");
        if (!"offer".equals(offer.getString("type"))) throw new IllegalArgumentException("无效的视频连接请求。");
        Session session = new Session(id);
        current = session;
        try {
            PeerConnection.RTCConfiguration config = new PeerConnection.RTCConfiguration(Collections.emptyList());
            config.sdpSemantics = PeerConnection.SdpSemantics.UNIFIED_PLAN;
            config.tcpCandidatePolicy = PeerConnection.TcpCandidatePolicy.DISABLED;
            // Android can report a completed, empty first gathering round before
            // ConnectivityManager delivers the Wi-Fi interface. Keep gathering for it.
            config.continualGatheringPolicy = PeerConnection.ContinualGatheringPolicy.GATHER_CONTINUALLY;
            PeerConnection pc = factory.createPeerConnection(config, session);
            session.pc = pc;
            if (pc == null) throw new IllegalStateException("无法建立手机 WebRTC 会话。");
            pc.setAudioPlayout(false);
            pc.setAudioRecording(false);
            SdpStep setRemote = new SdpStep();
            pc.setRemoteDescription(setRemote, new SessionDescription(SessionDescription.Type.OFFER, offer.getString("sdp")));
            setRemote.await();
            boolean added = false;
            for (RtpTransceiver tr : pc.getTransceivers()) {
                if (!added && tr.getMediaType() == MediaStreamTrack.MediaType.MEDIA_TYPE_VIDEO) {
                    tr.setDirection(RtpTransceiver.RtpTransceiverDirection.SEND_ONLY);
                    added = tr.getSender().setTrack(track, false);
                } else tr.setDirection(RtpTransceiver.RtpTransceiverDirection.INACTIVE);
            }
            if (!added) throw new IllegalStateException("主控没有提供可用的视频通道。");
            SdpStep create = new SdpStep();
            pc.createAnswer(create, new MediaConstraints());
            SessionDescription answer = create.await();
            if (!answer.description.toLowerCase(Locale.ROOT).contains("h264/90000"))
                throw new IllegalStateException("手机编码器与主控端未能协商 H.264。");
            SdpStep local = new SdpStep();
            pc.setLocalDescription(local, answer);
            local.await();
            session.lanCandidate.await(6, TimeUnit.SECONDS);
            String sdp = pc.getLocalDescription().description;
            if (revoked || !sdp.contains("a=candidate:")) throw new IllegalStateException("手机未获得可用的局域网媒体地址。");
            pc.setBitrate(null, null, 5_000_000);
            serial.schedule(() -> {
                if (current == session && !session.open) end(session);
            }, 20, TimeUnit.SECONDS);
            return MainActivity.json("type", "answer", "sdp", sdp).toString();
        } catch (Exception e) {
            android.util.Log.w("Linzhuo", "WebRTC 协商失败", e);
            end(session);
            throw e;
        }
    }
    private static final class SdpStep implements SdpObserver {
        final CompletableFuture<SessionDescription> result = new CompletableFuture<>();
        public void onCreateSuccess(SessionDescription s) { result.complete(s); }
        public void onSetSuccess() { result.complete(null); }
        public void onCreateFailure(String detail) { result.completeExceptionally(new IllegalStateException(detail)); }
        public void onSetFailure(String detail) { onCreateFailure(detail); }
        SessionDescription await() throws Exception { return result.get(3, TimeUnit.SECONDS); }
    }

    private final class Session implements PeerConnection.Observer {
        final String id;
        final CountDownLatch lanCandidate = new CountDownLatch(1);
        final Map<String,DataChannel> channels = new HashMap<>();
        PeerConnection pc;
        boolean open, input;
        int epoch;
        ScheduledFuture<?> recovery;
        Session(String id) { this.id = id; }
        public void onIceGatheringChange(PeerConnection.IceGatheringState state) {}
        public void onConnectionChange(PeerConnection.PeerConnectionState state) {
            enqueue(() -> {
                if (current != this) return;
                if (state == PeerConnection.PeerConnectionState.FAILED || state == PeerConnection.PeerConnectionState.CLOSED) {
                    end(this);
                } else if (state == PeerConnection.PeerConnectionState.DISCONNECTED && recovery == null) {
                    // Match the viewer's five-second grace period, with input suspended throughout.
                    recovery = serial.schedule(() -> end(this), 5, TimeUnit.SECONDS);
                    updateInput(true);
                } else if (state == PeerConnection.PeerConnectionState.CONNECTED && recovery != null) {
                    recovery.cancel(false);
                    recovery = null;
                    updateInput(true);
                }
            });
        }
        public void onDataChannel(DataChannel channel) { enqueue(() -> attach(this, channel)); }
        public void onSignalingChange(PeerConnection.SignalingState s) {}
        public void onIceConnectionChange(PeerConnection.IceConnectionState s) {}
        public void onIceConnectionReceivingChange(boolean b) {}
        public void onIceCandidate(IceCandidate c) {
            if (c.sdp.contains(" " + address + " ")) lanCandidate.countDown();
        }
        public void onIceCandidatesRemoved(IceCandidate[] c) {}
        public void onAddStream(MediaStream stream) {}
        public void onRemoveStream(MediaStream stream) {}
        public void onRenegotiationNeeded() {}
    }
    private void attach(Session s, DataChannel dc) {
        String label = dc.label();
        if (s != current || !("control".equals(label) || "pointer".equals(label)) || s.channels.containsKey(label)) {
            dc.close(); dc.dispose(); return;
        }
        s.channels.put(label, dc);
        if (!"control".equals(label)) return; // Hover cannot be represented by a touchscreen.
        dc.registerObserver(new DataChannel.Observer() {
            public void onBufferedAmountChange(long bytes) {}
            public void onStateChange() { enqueue(() -> { if (current == s) channelState(s, dc); }); }
            public void onMessage(DataChannel.Buffer b) {
                if (revoked || b.binary || b.data.remaining() > 1024) return;
                String message = StandardCharsets.UTF_8.decode(b.data).toString();
                enqueue(() -> {
                    if (current == s && s.input && !revoked && control.requested() && size().equals(width, height))
                        AndroidInputService.handleMessage(message, s.epoch, width, height);
                });
            }
        });
        channelState(s, dc);
    }
    private void channelState(Session s, DataChannel dc) {
        if (dc.state() == DataChannel.State.OPEN && !s.open) {
            s.open = true;
            updateInput(true);
        } else if (dc.state() == DataChannel.State.CLOSED || dc.state() == DataChannel.State.CLOSING) end(s);
    }
    private void updateInput() { updateInput(false); }
    private void updateInput(boolean announce) {
        Session s = current;
        if (s == null || !s.open) return;
        Point display = size();
        boolean allowed = !revoked && s.recovery == null && control.allows(display.x, display.y, AndroidInputService.isAvailable());
        if (!announce && s.input == allowed) return;
        s.input = allowed;
        s.epoch++;
        AndroidInputService.setSessionEnabled(allowed);
        if (s.recovery != null) {
            events.state("连接中断，正在等待恢复…", false);
            return;
        }
        DataChannel dc = s.channels.get("control");
        if (dc != null && dc.state() == DataChannel.State.OPEN) {
            String caps = MainActivity.json("type","capabilities","hostOS","android","input",allowed,
                "androidRecents",allowed,"androidGestureEpoch",allowed ? s.epoch : 0,"androidLandscape",width > height,
                "positionedWheel",true,"audio",false,"mic",false,"files",false,"clipboard",false).toString();
            dc.send(new DataChannel.Buffer(ByteBuffer.wrap(caps.getBytes(StandardCharsets.UTF_8)), false));
        }
        events.state(allowed ? "对方已连接，可操作这台手机。" : "对方已连接，仅可观看手机屏幕。", allowed);
    }
    @Override public void disconnect(String id) {
        enqueue(() -> { if (current != null && current.id.equals(id)) end(current); });
    }
    private void end(Session s) {
        if (current != s) return;
        current = null;
        if (s.recovery != null) s.recovery.cancel(false);
        AndroidInputService.setSessionEnabled(false);
        for (Map.Entry<String, DataChannel> entry : s.channels.entrySet()) {
            DataChannel dc = entry.getValue();
            if ("control".equals(entry.getKey())) dc.unregisterObserver();
            dc.close();
            dc.dispose();
        }
        if (s.pc != null) s.pc.dispose();
        events.disconnected(s.id);
        if (!revoked) events.state("连接已断开，其他设备可从「附近设备」重新请求连接。", control.requested());
    }
    void revoke() {
        revoked = true;
        AndroidInputService.setSessionEnabled(false);
    }
    void refreshInput() { enqueue(this::updateInput); }
    void close() {
        revoke();
        try {
            serial.submit(() -> {
                if (current != null) end(current);
                displays.unregisterDisplayListener(this);
                if (capture != null) {
                    try { capture.stopCapture(); } catch (RuntimeException ignored) { }
                    capture.dispose();
                }
                if (track != null) track.dispose();
                if (source != null) source.dispose();
                if (texture != null) texture.dispose();
                if (factory != null) factory.dispose();
                if (egl != null) egl.release();
            }).get();
        } catch (Exception e) { android.util.Log.w("Linzhuo", "屏幕共享清理未完成", e); }
        finally { serial.shutdownNow(); }
    }
}
