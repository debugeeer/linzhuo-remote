package net.linzhuo.android;

import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.Proxy;
import java.net.Socket;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import java.security.cert.CertificateException;
import java.security.cert.X509Certificate;
import java.util.Base64;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLException;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.SSLSocketFactory;
import javax.net.ssl.TrustManager;
import javax.net.ssl.X509TrustManager;

public final class PeerSignaling {
    private static final int MAX_BODY = 128 * 1024;
    private static final Pattern INVITE = Pattern.compile(
            "(?i:lanremote)://([0-9.]{7,15}):([0-9]{1,5})\\?([^#\\s]+)");
    private static final Pattern TOKEN = Pattern.compile("[A-Za-z0-9_-]{43}");
    private static final Pattern FINGERPRINT = Pattern.compile("[0-9a-fA-F]{64}");
    private static final String INVALID_INVITE = "配对链接无效，请完整复制被控设备显示的链接";

    private PeerSignaling() {}

    public static final class Result {
        public final int status;
        public final String body;

        Result(int status, String body) {
            this.status = status;
            this.body = body;
        }
    }

    static Result error(int status, String message) {
        return new Result(status, "{\"error\":" + JSONObject.quote(message) + "}");
    }

    static final class Invite {
        final String ip;
        final int port;
        final byte[] fingerprint;
        final String token;

        Invite(String raw) {
            Matcher match = INVITE.matcher(raw.trim());
            if (!match.matches() || !localIPv4(match.group(1))) {
                throw new IllegalArgumentException(INVALID_INVITE);
            }
            ip = match.group(1);
            port = Integer.parseInt(match.group(2));
            String[] fields = match.group(3).split("&", -1);
            if (port < 1 || port > 65535 || fields.length != 2) {
                throw new IllegalArgumentException(INVALID_INVITE);
            }
            String pin = null;
            String credential = null;
            for (String field : fields) {
                if (field.startsWith("fp=")) pin = field.substring(3);
                if (field.startsWith("token=")) credential = field.substring(6);
            }
            if (pin == null || !FINGERPRINT.matcher(pin).matches() ||
                    credential == null || !TOKEN.matcher(credential).matches()) {
                throw new IllegalArgumentException(INVALID_INVITE);
            }
            // The desktop uses strict, unpadded Base64URL for its 32-byte bearer token.
            byte[] decoded = Base64.getUrlDecoder().decode(credential);
            if (!credential.equals(Base64.getUrlEncoder().withoutPadding().encodeToString(decoded))) {
                throw new IllegalArgumentException(INVALID_INVITE);
            }
            token = credential;
            fingerprint = decodeFingerprint(pin);
        }
    }

    static byte[] decodeFingerprint(String pin) {
        if (pin == null || !FINGERPRINT.matcher(pin).matches()) throw new IllegalArgumentException(INVALID_INVITE);
        byte[] fingerprint = new byte[32];
        for (int i = 0; i < fingerprint.length; i++) {
            fingerprint[i] = (byte) Integer.parseInt(pin.substring(2 * i, 2 * i + 2), 16);
        }
        return fingerprint;
    }

    static boolean localIPv4(String ip) {
        if (ip == null || !ip.matches("[0-9.]{7,15}")) return false;
        String[] words = ip.split("\\.", -1);
        if (words.length != 4) return false;
        for (String word : words) {
            if (word.isEmpty() || word.length() > 3 || (word.length() > 1 && word.startsWith("0"))
                    || Integer.parseInt(word) > 255) return false;
        }
        int first = Integer.parseInt(words[0]);
        int second = Integer.parseInt(words[1]);
        return first == 10 || first == 127 || (first == 172 && second >= 16 && second <= 31)
                || (first == 192 && second == 168) || (first == 169 && second == 254);
    }

    public static Result post(String path, String body) throws Exception {
        boolean connect = "/api/connect".equals(path);
        if (!connect && !"/api/disconnect".equals(path)) return error(404, "未知信令接口");
        if (body == null || body.getBytes(StandardCharsets.UTF_8).length > MAX_BODY) {
            return error(400, "信令请求过大或为空");
        }
        Invite invite;
        JSONObject request = new JSONObject();
        String screen = null;
        try {
            JSONObject local = new JSONObject(body);
            invite = new Invite(local.getString("invite"));
            if (connect) {
                JSONObject offer = local.getJSONObject("offer");
                if (!"offer".equals(offer.getString("type")) || offer.getString("sdp").isEmpty()) {
                    return error(400, "连接描述无效");
                }
                request.put("offer", new JSONObject().put("type", "offer").put("sdp", offer.getString("sdp")));
                request.put("preset", local.getString("preset"));
                int width = local.optInt("viewerWidth"), height = local.optInt("viewerHeight");
                if (width >= 640 && height >= 480) screen = width + "x" + height;
            } else {
                String session = local.getString("session");
                if (session.isEmpty()) return error(400, "会话编号无效");
                request.put("session", session);
            }
        } catch (IllegalArgumentException invalid) {
            return error(400, INVALID_INVITE);
        } catch (JSONException invalid) {
            return error(400, "信令请求格式无效");
        }

        HttpsURLConnection client = pinnedPost(invite.ip, invite.port, invite.fingerprint,
                connect ? "/connect" : "/disconnect", connect ? 18000 : 14000);
        try {
            client.setRequestProperty("Authorization", "Bearer " + invite.token);
            if (screen != null) client.setRequestProperty("X-Linzhuo-Screen", screen);
            writeObject(client, request);
            int status = client.getResponseCode();
            if (status == 204) return new Result(status, "");
            if (status != 200 && status < 400) return error(502, "被控端返回了无效的连接响应");
            try (InputStream stream = status >= 400 ? client.getErrorStream() : client.getInputStream()) {
                return new Result(status, readObject(stream, MAX_BODY).toString());
            } catch (IOException | JSONException invalid) {
                return error(502, "被控端返回了无效的连接响应");
            }
        } catch (SSLException invalid) {
            return error(502, "TLS 校验失败，请检查配对链接中的证书指纹和手机时间");
        } catch (IOException unavailable) {
            return error(502, "无法连接被控端 " + invite.ip + ":" + invite.port + "，请确认双方在同一局域网且对方已开启共享或被控");
        } finally {
            client.disconnect();
        }
    }

    static HttpsURLConnection pinnedPost(String ip, int port, byte[] pin, String path, int timeout)
            throws IOException, GeneralSecurityException {
        URL target = new URL("https", ip, port, path);
        HttpsURLConnection client = (HttpsURLConnection) target.openConnection(Proxy.NO_PROXY);
        client.setSSLSocketFactory(pinnedFactory(pin));
        // The exact leaf certificate identifies the peer at this numeric LAN address.
        client.setHostnameVerifier((host, session) -> ip.equals(host) && "TLSv1.3".equals(session.getProtocol()));
        client.setInstanceFollowRedirects(false);
        client.setUseCaches(false);
        client.setConnectTimeout(4000);
        client.setReadTimeout(timeout);
        client.setRequestMethod("POST");
        client.setDoOutput(true);
        client.setRequestProperty("Content-Type", "application/json");
        client.setRequestProperty("Connection", "close");
        return client;
    }

    static void writeObject(HttpsURLConnection client, JSONObject request) throws IOException {
        byte[] data = request.toString().getBytes(StandardCharsets.UTF_8);
        client.setFixedLengthStreamingMode(data.length);
        try (OutputStream stream = client.getOutputStream()) {
            stream.write(data);
        }
    }

    static JSONObject readObject(InputStream input, int limit) throws IOException, JSONException {
        if (input == null) throw new IOException("empty body");
        ByteArrayOutputStream data = new ByteArrayOutputStream();
        byte[] chunk = new byte[8192];
        int read;
        while ((read = input.read(chunk)) != -1) {
            if (data.size() + read > limit) throw new IOException("body too large");
            data.write(chunk, 0, read);
        }
        return new JSONObject(new String(data.toByteArray(), StandardCharsets.UTF_8));
    }

    private static SSLSocketFactory pinnedFactory(byte[] fingerprint) throws GeneralSecurityException {
        X509TrustManager pin = new X509TrustManager() {
            @Override public void checkServerTrusted(X509Certificate[] chain, String authType) throws CertificateException {
                if (chain == null || chain.length != 1) throw new CertificateException("unexpected certificate chain");
                X509Certificate certificate = chain[0];
                certificate.checkValidity();
                try {
                    if (!MessageDigest.isEqual(fingerprint, MessageDigest.getInstance("SHA-256").digest(certificate.getEncoded()))) {
                        throw new CertificateException("fingerprint mismatch");
                    }
                } catch (java.security.NoSuchAlgorithmException unavailable) {
                    throw new CertificateException(unavailable);
                }
            }
            @Override public void checkClientTrusted(X509Certificate[] chain, String authType) throws CertificateException {
                throw new CertificateException("client certificates are unsupported");
            }
            @Override public X509Certificate[] getAcceptedIssuers() { return new X509Certificate[0]; }
        };
        SSLContext context = SSLContext.getInstance("TLSv1.3");
        context.init(null, new TrustManager[]{pin}, null);
        return new TLS13Sockets(context.getSocketFactory());
    }

    // Some providers enable TLS 1.2 even when the SSLContext is named TLSv1.3.
    private static final class TLS13Sockets extends SSLSocketFactory {
        private final SSLSocketFactory delegate;
        TLS13Sockets(SSLSocketFactory delegate) { this.delegate = delegate; }
        private Socket tls13(Socket socket) {
            ((SSLSocket) socket).setEnabledProtocols(new String[]{"TLSv1.3"});
            return socket;
        }
        @Override public String[] getDefaultCipherSuites() { return delegate.getDefaultCipherSuites(); }
        @Override public String[] getSupportedCipherSuites() { return delegate.getSupportedCipherSuites(); }
        @Override public Socket createSocket() throws IOException { return tls13(delegate.createSocket()); }
        @Override public Socket createSocket(Socket s, String host, int port, boolean close) throws IOException { return tls13(delegate.createSocket(s, host, port, close)); }
        @Override public Socket createSocket(String host, int port) throws IOException { return tls13(delegate.createSocket(host, port)); }
        @Override public Socket createSocket(String host, int port, InetAddress local, int lp) throws IOException { return tls13(delegate.createSocket(host, port, local, lp)); }
        @Override public Socket createSocket(InetAddress host, int port) throws IOException { return tls13(delegate.createSocket(host, port)); }
        @Override public Socket createSocket(InetAddress host, int port, InetAddress local, int lp) throws IOException { return tls13(delegate.createSocket(host, port, local, lp)); }
    }
}
