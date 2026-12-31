package net.linzhuo.android;

import android.security.keystore.KeyGenParameterSpec;
import android.security.keystore.KeyProperties;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.Closeable;
import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.math.BigInteger;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.net.Socket;
import java.net.SocketTimeoutException;
import java.nio.charset.StandardCharsets;
import java.security.KeyPairGenerator;
import java.security.KeyStore;
import java.security.MessageDigest;
import java.security.Principal;
import java.security.PrivateKey;
import java.security.SecureRandom;
import java.security.cert.X509Certificate;
import java.security.spec.ECGenParameterSpec;
import java.util.Base64;
import java.util.Date;
import java.util.Enumeration;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.UUID;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.ScheduledThreadPoolExecutor;
import java.util.concurrent.SynchronousQueue;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import javax.net.ssl.KeyManager;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLEngine;
import javax.net.ssl.SSLServerSocket;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.X509ExtendedKeyManager;
import javax.security.auth.x500.X500Principal;

/** One explicitly started Android screen-sharing invitation, bound to a selected LAN interface. */
public final class AndroidHostServer implements Closeable {
    public interface Handler {
        String connect(String session, String offerJson) throws Exception;
        void disconnect(String session);
        default void approvalChanged() {}
    }

    private static final String KEY_PREFIX = "net.linzhuo.android.screen.";
    private static boolean clearedPreviousProcess;
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final int MAX_BODY = 128 * 1024;
    private final Handler handler;
    private final SSLServerSocket listener;
    private final String token;
    private final String address;
    private final String fingerprint;
    private final String keyAlias;
    private final ThreadPoolExecutor workers = new ThreadPoolExecutor(0, 4, 15, TimeUnit.SECONDS, new SynchronousQueue<>());
    private final ScheduledThreadPoolExecutor deadlines = new ScheduledThreadPoolExecutor(1);
    private final Set<Socket> incoming = new HashSet<>();
    private boolean closed;
    private String session;
    private String sessionSource, sessionToken;
    private Approval pending, grant;

    private static class Approval {
        final String id = UUID.randomUUID().toString();
        final String name, source;
        final long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(22);
        int result;
        String token;
        long expires;
        Approval(String name, String source) { this.name = name; this.source = source; }
    }

    public static synchronized AndroidHostServer start(String ipv4, Handler handler) throws Exception {
        if (!PeerSignaling.localIPv4(ipv4)) throw new IOException("请选择可用的局域网 IPv4 地址");
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        if (!clearedPreviousProcess) {
            // A killed process cannot run close(). Only discard old screen-sharing keys.
            Enumeration<String> entries = store.aliases();
            while (entries.hasMoreElements()) {
                String entry = entries.nextElement();
                if (entry.startsWith(KEY_PREFIX)) store.deleteEntry(entry);
            }
            clearedPreviousProcess = true;
        }
        String alias = KEY_PREFIX + UUID.randomUUID();
        try {
            long now = System.currentTimeMillis();
            KeyPairGenerator keys = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore");
            keys.initialize(new KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN | KeyProperties.PURPOSE_VERIFY)
                    .setAlgorithmParameterSpec(new ECGenParameterSpec("secp256r1"))
                    // Conscrypt signs its already-hashed TLS transcript with NONEwithECDSA.
                    // SHA-256 is also needed to create the self-signed leaf certificate.
                    .setDigests(KeyProperties.DIGEST_NONE, KeyProperties.DIGEST_SHA256)
                    .setCertificateSubject(new X500Principal("CN=Linzhuo"))
                    .setCertificateSerialNumber(new BigInteger(128, RANDOM).add(BigInteger.ONE))
                    .setCertificateNotBefore(new Date(now - TimeUnit.HOURS.toMillis(1)))
                    .setCertificateNotAfter(new Date(now + TimeUnit.DAYS.toMillis(365)))
                    .build());
            PrivateKey privateKey = keys.generateKeyPair().getPrivate();
            X509Certificate certificate = (X509Certificate) store.getCertificate(alias);
            return new AndroidHostServer(ipv4, handler, privateKey, certificate, alias);
        } catch (Exception failure) {
            store.deleteEntry(alias);
            throw failure;
        }
    }

    AndroidHostServer(String ip, Handler handler, PrivateKey privateKey, X509Certificate certificate, String alias) throws Exception {
        this.handler = handler;
        keyAlias = alias;
        token = newToken();
        StringBuilder pin = new StringBuilder(64);
        for (byte octet : MessageDigest.getInstance("SHA-256").digest(certificate.getEncoded())) {
            pin.append(Character.forDigit((octet >> 4) & 15, 16)).append(Character.forDigit(octet & 15, 16));
        }
        SSLContext tls = SSLContext.getInstance("TLSv1.3");
        tls.init(new KeyManager[]{new ServerKey(privateKey, certificate)}, null, null);
        listener = (SSLServerSocket) tls.getServerSocketFactory().createServerSocket();
        try {
            listener.setEnabledProtocols(new String[]{"TLSv1.3"});
            listener.bind(new InetSocketAddress(InetAddress.getByName(ip), 0), 8);
            address = ip + ":" + listener.getLocalPort();
            fingerprint = pin.toString();
            deadlines.setRemoveOnCancelPolicy(true);
            new Thread(this::accept, "linzhuo-host-tls").start();
        } catch (Exception failure) {
            listener.close();
            throw failure;
        }
    }

    private static String newToken() {
        byte[] credential = new byte[32];
        RANDOM.nextBytes(credential);
        return Base64.getUrlEncoder().withoutPadding().encodeToString(credential);
    }

    public String address() { return address; }
    public String fingerprint() { return fingerprint; }
    private String invite(String secret) { return "lanremote://" + address + "?fp=" + fingerprint + "&token=" + secret; }
    public String invite() { return invite(token); }

    public synchronized JSONObject pendingRequest() {
        if (pending == null || System.nanoTime() >= pending.deadline) return null;
        try {
            return new JSONObject().put("id", pending.id).put("name", pending.name).put("address", pending.source);
        } catch (JSONException impossible) { throw new IllegalStateException(impossible); }
    }

    public synchronized boolean approve(String id, boolean allow) {
        if (closed || pending == null || !pending.id.equals(id) || System.nanoTime() >= pending.deadline) return false;
        if (allow) {
            pending.token = newToken();
            pending.expires = System.nanoTime() + TimeUnit.SECONDS.toNanos(15);
            grant = pending;
        }
        pending.result = allow ? 200 : 403;
        pending = null;
        return true;
    }

    private static boolean sameToken(String expected, String actual) {
        return expected != null && actual != null && MessageDigest.isEqual(expected.getBytes(StandardCharsets.US_ASCII),
                actual.getBytes(StandardCharsets.US_ASCII));
    }

    private boolean validGrant(String source, String secret) {
        return grant != null && System.nanoTime() < grant.expires && grant.source.equals(source) && sameToken(grant.token, secret);
    }

    /** The WebRTC side has already closed the identified session. Ignore stale callbacks. */
    public synchronized void closeSession(String id) {
        if (id != null && id.equals(session)) { session = null; sessionSource = null; sessionToken = null; }
    }

    private synchronized String claim(String source, String secret) throws Invalid {
        if (closed) throw new Invalid(503, "屏幕共享已停止");
        if (!sameToken(token, secret) && !validGrant(source, secret)) throw new Invalid(403, "配对授权已失效");
        if (session != null) throw new Invalid(409, "手机已有主控连接，请先断开该连接");
        if (pending != null) { pending.result = 409; pending = null; }
        grant = null;
        sessionSource = source;
        sessionToken = secret;
        session = UUID.randomUUID().toString();
        return session;
    }

    private void disconnect(String id) {
        synchronized (this) {
            if (id == null || !id.equals(session)) return;
            closeSession(id);
        }
        handler.disconnect(id);
    }

    private void accept() {
        try {
            while (!listener.isClosed()) {
                SSLSocket socket = (SSLSocket) listener.accept();
                synchronized (this) {
                    if (closed || !PeerSignaling.localIPv4(socket.getInetAddress().getHostAddress())) {
                        closeSocket(socket);
                        continue;
                    }
                    incoming.add(socket);
                    try {
                        workers.execute(() -> serve(socket));
                    } catch (RejectedExecutionException busy) {
                        incoming.remove(socket);
                        closeSocket(socket);
                    }
                }
            }
        } catch (IOException stopped) {
            if (!listener.isClosed()) close();
        }
    }

    private void serve(SSLSocket socket) {
        ScheduledFuture<?> deadline = null;
        try (SSLSocket connection = socket) {
            // The absolute deadline also bounds slow peers that send one byte before each idle timeout.
            deadline = deadlines.schedule(() -> closeSocket(socket), 25, TimeUnit.SECONDS);
            connection.setSoTimeout(6000);
            connection.startHandshake();
            BufferedInputStream input = new BufferedInputStream(connection.getInputStream());
            OutputStream output = connection.getOutputStream();
            try {
                request(connection, input, output);
            } catch (Invalid invalid) {
                respond(output, invalid.status, new JSONObject().put("error", invalid.getMessage()).toString());
            } catch (JSONException invalid) {
                respond(output, 400, "{\"error\":\"连接请求格式无效\"}");
            }
        } catch (Exception stopped) {
            // The peer may cancel the handshake or the owner may revoke sharing.
        } finally {
            if (deadline != null) deadline.cancel(false);
            synchronized (this) { incoming.remove(socket); }
        }
    }

    private void request(SSLSocket connection, InputStream input, OutputStream output) throws Exception {
        byte[] header = readHeader(input);
        String[] lines = new String(header, StandardCharsets.US_ASCII).split("\r\n");
        boolean connect = "POST /connect HTTP/1.1".equals(lines[0]);
        boolean approval = "POST /request HTTP/1.1".equals(lines[0]);
        if (!connect && !approval && !"POST /disconnect HTTP/1.1".equals(lines[0])) throw new Invalid(404, "未知信令接口");
        Map<String, String> headers = new HashMap<>();
        for (int i = 1; i < lines.length; i++) {
            int colon = lines[i].indexOf(':');
            if (colon < 1) throw new Invalid(400, "HTTP 请求格式无效");
            String name = lines[i].substring(0, colon).toLowerCase(Locale.ROOT);
            if (!name.matches("[a-z0-9-]+") || headers.put(name, lines[i].substring(colon + 1).trim()) != null) {
                throw new Invalid(400, "HTTP 请求头无效");
            }
        }
        String source = connection.getInetAddress().getHostAddress();
        String auth = headers.get("authorization");
        String supplied = auth != null && auth.startsWith("Bearer ") ? auth.substring(7) : null;
        if (approval) {
            if (!directPeer(connection.getLocalAddress(), connection.getInetAddress())) throw new Invalid(403, "此设备需要机主提供的配对链接");
        } else synchronized (this) {
            boolean permitted = sameToken(token, supplied) || (connect ? validGrant(source, supplied)
                    : source.equals(sessionSource) && sameToken(sessionToken, supplied));
            if (!permitted) throw new Invalid(403, "配对链接无效或已失效");
        }
        String size = headers.get("content-length");
        if (size == null || !size.matches("[0-9]{1,6}") || headers.containsKey("transfer-encoding")) {
            throw new Invalid(400, "信令请求长度无效");
        }
        int length = Integer.parseInt(size);
        if (length == 0 || length > (approval ? 1024 : MAX_BODY)) throw new Invalid(413, "信令请求长度无效");
        String mime = headers.get("content-type");
        if (mime == null || !"application/json".equalsIgnoreCase(mime.split(";", 2)[0].trim())) {
            throw new Invalid(400, "信令请求需要使用 JSON");
        }
        byte[] data = new byte[length];
        for (int offset = 0; offset < length;) {
            int read = input.read(data, offset, length - offset);
            if (read == -1) throw new EOFException();
            offset += read;
        }
        JSONObject body = new JSONObject(new String(data, StandardCharsets.UTF_8));
        if (approval) {
            Object name = body.opt("name");
            if (!(name instanceof String) || !validName((String)name)) throw new Invalid(400, "请求中的设备名称无效");
            requestApproval(connection, input, output, (String)name, source);
            return;
        }
        if (!connect) {
            String id = body.getString("session");
            if (id.isEmpty()) throw new Invalid(400, "会话编号无效");
            String authorized;
            synchronized (this) {
                if (!sameToken(token, supplied) && !(source.equals(sessionSource) && sameToken(sessionToken, supplied))) {
                    throw new Invalid(403, "配对授权已失效");
                }
                authorized = session;
            }
            if (id.equals(authorized)) disconnect(id);
            respond(output, 204, "");
            return;
        }
        JSONObject offer = body.getJSONObject("offer");
        if (!"offer".equals(offer.getString("type")) || offer.getString("sdp").isEmpty()) {
            throw new Invalid(400, "连接描述无效");
        }
        String id = claim(source, supplied);
        boolean delivered = false;
        try {
            String answer;
            try {
                answer = handler.connect(id, offer.toString());
            } catch (Exception rejected) {
                // A 400 triggers the viewer's legacy preset retry, but claim already spent the grant.
                throw new Invalid(422, "手机未能协商连接，请确认屏幕共享仍在运行");
            }
            JSONObject sdp = new JSONObject(answer);
            if (!"answer".equals(sdp.getString("type")) || sdp.getString("sdp").isEmpty()) {
                throw new Invalid(500, "手机未能生成连接应答");
            }
            synchronized (this) {
                if (!id.equals(session)) throw new Invalid(409, "本次连接已结束");
            }
            String reply = new JSONObject().put("session", id).put("answer", sdp).toString();
            if (reply.getBytes(StandardCharsets.UTF_8).length > MAX_BODY) throw new Invalid(500, "连接应答过大");
            respond(output, 200, reply);
            delivered = true;
        } catch (JSONException malformedAnswer) {
            throw new Invalid(500, "手机未能生成连接应答");
        } finally {
            if (!delivered) disconnect(id);
        }
    }

    private static boolean validName(String name) {
        if (name.isEmpty() || name.codePointCount(0, name.length()) > 64 || name.getBytes(StandardCharsets.UTF_8).length > 128) return false;
        int first = name.codePointAt(0), last = name.codePointBefore(name.length());
        if (Character.isWhitespace(first) || Character.isSpaceChar(first) || Character.isWhitespace(last) || Character.isSpaceChar(last)) return false;
        for (int i = 0; i < name.length();) {
            int cp = name.codePointAt(i);
            if (Character.isISOControl(cp) || Character.getType(cp) == Character.FORMAT || Character.getType(cp) == Character.SURROGATE) return false;
            i += Character.charCount(cp);
        }
        return true;
    }

    private static boolean directPeer(InetAddress local, InetAddress remote) throws IOException {
        if (local.isLoopbackAddress()) return remote.isLoopbackAddress();
        NetworkInterface nic = NetworkInterface.getByInetAddress(local);
        if (nic == null) return false;
        for (InterfaceAddress bound : nic.getInterfaceAddresses()) {
            if (!local.equals(bound.getAddress())) continue;
            byte[] a = local.getAddress(), b = remote.getAddress();
            int bits = bound.getNetworkPrefixLength();
            if (a.length != 4 || b.length != 4 || bits < 1 || bits > 32) return false;
            for (int i = 0; i < bits; i++) {
                if (((a[i / 8] ^ b[i / 8]) & (128 >> (i % 8))) != 0) return false;
            }
            return true;
        }
        return false;
    }

    private void requestApproval(SSLSocket socket, InputStream in, OutputStream out, String name, String source) throws Exception {
        Approval p = new Approval(name, source);
        synchronized (this) {
            if (closed) throw new Invalid(503, "屏幕共享已停止");
            if (session != null || pending != null || (grant != null && System.nanoTime() < grant.expires)) {
                throw new Invalid(409, "手机已有主控或正在处理另一项连接");
            }
            pending = p;
        }
        boolean delivered = false;
        try {
            handler.approvalChanged();
            // A waiting HTTP client normally sends no more bytes. Observe its cancellation
            // promptly so a stale on-screen approval cannot authorize a later request.
            socket.setSoTimeout(200);
            for (;;) {
                synchronized (this) {
                    if (closed) throw new Invalid(503, "屏幕共享已停止");
                    if (p.result == 403) throw new Invalid(403, "手机已拒绝连接请求");
                    if (p.result == 409) throw new Invalid(409, "手机已接入另一台主控设备");
                    if (p.result == 200) {
                        if (grant != p || System.nanoTime() >= p.expires) throw new Invalid(409, "本次授权已失效");
                        break;
                    }
                    if (System.nanoTime() >= p.deadline) throw new Invalid(408, "手机未在规定时间内确认连接");
                }
                try {
                    if (in.read() < 0) throw new EOFException();
                    throw new Invalid(400, "请求包含意外的数据");
                } catch (SocketTimeoutException waiting) { /* Check local approval. */ }
            }
            respond(out, 200, new JSONObject().put("invite", invite(p.token)).toString());
            delivered = true;
        } finally {
            synchronized (this) {
                if (pending == p) pending = null;
                if (!delivered && grant == p) grant = null;
            }
            handler.approvalChanged();
        }
    }

    private static byte[] readHeader(InputStream in) throws IOException, Invalid {
        ByteArrayOutputStream header = new ByteArrayOutputStream();
        int lastFour = 0;
        while (header.size() < 8192) {
            int next = in.read();
            if (next < 0) throw new EOFException();
            if (next == 0 || next > 127) throw new Invalid(400, "HTTP 请求头无效");
            header.write(next);
            lastFour = (lastFour << 8) | next;
            if (lastFour == 0x0d0a0d0a) return header.toByteArray();
        }
        throw new Invalid(431, "HTTP 请求头过大");
    }

    private static void respond(OutputStream out, int status, String body) throws IOException {
        byte[] data = body.getBytes(StandardCharsets.UTF_8);
        String headers = "HTTP/1.1 " + status + (status == 200 ? " OK" : status == 204 ? " No Content" : " Error")
                + "\r\nConnection: close\r\nCache-Control: no-store\r\nContent-Type: application/json; charset=utf-8\r\n"
                + (status == 204 ? "" : "Content-Length: " + data.length + "\r\n") + "\r\n";
        out.write(headers.getBytes(StandardCharsets.US_ASCII));
        out.write(data);
        out.flush();
    }

    @Override public void close() {
        String previous;
        Socket[] sockets;
        synchronized (this) {
            if (closed) return;
            closed = true;
            previous = session;
            closeSession(session);
            pending = null;
            grant = null;
            sockets = incoming.toArray(new Socket[0]);
        }
        try { listener.close(); } catch (IOException ignored) {}
        for (Socket socket : sockets) closeSocket(socket);
        deadlines.shutdownNow();
        workers.shutdownNow();
        try {
            if (previous != null) handler.disconnect(previous);
        } finally {
            if (keyAlias != null) {
                try {
                    KeyStore keys = KeyStore.getInstance("AndroidKeyStore");
                    keys.load(null);
                    keys.deleteEntry(keyAlias);
                } catch (Exception ignored) { /* Removed on next process startup if the keystore was unavailable. */ }
            }
        }
    }

    private static void closeSocket(Socket socket) {
        try { socket.close(); } catch (IOException ignored) {}
    }

    private static final class Invalid extends Exception {
        final int status;
        Invalid(int status, String message) { super(message); this.status = status; }
    }

    private static final class ServerKey extends X509ExtendedKeyManager {
        final PrivateKey key;
        final X509Certificate certificate;
        ServerKey(PrivateKey key, X509Certificate certificate) { this.key = key; this.certificate = certificate; }
        @Override public String chooseServerAlias(String type, Principal[] issuers, Socket socket) { return "EC".equals(type) ? "host" : null; }
        @Override public String chooseEngineServerAlias(String type, Principal[] issuers, SSLEngine engine) { return chooseServerAlias(type, issuers, null); }
        @Override public String[] getServerAliases(String type, Principal[] issuers) { return "EC".equals(type) ? new String[]{"host"} : null; }
        @Override public PrivateKey getPrivateKey(String alias) { return "host".equals(alias) ? key : null; }
        @Override public X509Certificate[] getCertificateChain(String alias) { return "host".equals(alias) ? new X509Certificate[]{certificate} : null; }
        @Override public String chooseClientAlias(String[] types, Principal[] issuers, Socket socket) { return null; }
        @Override public String[] getClientAliases(String type, Principal[] issuers) { return null; }
    }
}
