package net.linzhuo.android;

import org.json.JSONException;
import org.json.JSONObject;
import java.io.IOException;
import java.io.InputStream;
import java.net.SocketTimeoutException;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.MessageDigest;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLException;

/** One cancellable approval request to an address and certificate from the native discovery cache. */
final class NearbyClient {
    private volatile boolean cancelled;
    private HttpsURLConnection connection;

    void cancel() {
        HttpsURLConnection opened;
        synchronized (this) {
            cancelled = true;
            opened = connection;
        }
        if (opened != null) opened.disconnect();
    }

    PeerSignaling.Result request(String ip, int port, String fingerprint, String name) {
        HttpsURLConnection client = null;
        try {
            if (!PeerSignaling.localIPv4(ip) || port < 1 || port > 65535) {
                return PeerSignaling.error(400, "附近设备的地址无效。");
            }
            byte[] pin = PeerSignaling.decodeFingerprint(fingerprint);
            client = PeerSignaling.pinnedPost(ip, port, pin, "/request", 25000);
            synchronized (this) {
                if (cancelled) return PeerSignaling.error(499, "连接请求已取消。");
                connection = client;
            }
            PeerSignaling.writeObject(client, new JSONObject().put("name", requesterName(name)));
            int status = client.getResponseCode();
            if (status == 403) return PeerSignaling.error(status, "对方未授权此请求，请使用机主提供的配对链接。");
            if (status == 408) return PeerSignaling.error(status, "对方未在规定时间内确认连接，请重试。");
            if (status == 409) return PeerSignaling.error(status, "对方正在处理其他连接，请稍后重试。");
            if (status == 404 || status == 503) return PeerSignaling.error(status, "对方当前未接受附近请求，可粘贴机主的配对链接。");
            if (status == 200 && !cancelled) {
                try (InputStream stream = client.getInputStream()) {
                    String link = PeerSignaling.readObject(stream, 4096).getString("invite");
                    PeerSignaling.Invite invite = new PeerSignaling.Invite(link);
                    if (ip.equals(invite.ip) && port == invite.port && MessageDigest.isEqual(pin, invite.fingerprint)) {
                        return new PeerSignaling.Result(200, new JSONObject().put("invite", link).toString());
                    }
                }
            }
            return PeerSignaling.error(502, "附近设备返回的配对授权无效。");
        } catch (SSLException | GeneralSecurityException error) {
            return PeerSignaling.error(502, "附近设备证书校验失败，请刷新列表后重试。");
        } catch (SocketTimeoutException error) {
            return PeerSignaling.error(408, "连接请求超时，请确认对方设备仍在共享并留意授权提示。");
        } catch (IOException unavailable) {
            return cancelled ? PeerSignaling.error(499, "连接请求已取消。")
                    : PeerSignaling.error(502, "无法连接附近设备，请检查局域网和对方被控状态。");
        } catch (IllegalArgumentException | JSONException invalid) {
            return PeerSignaling.error(502, "附近设备返回的身份或授权格式无效。");
        } finally {
            synchronized (this) { connection = null; }
            if (client != null) client.disconnect();
        }
    }

    private static String requesterName(String name) {
        if (name == null) return "Android 手机";
        name = name.trim();
        if (name.isEmpty() || name.codePointCount(0, name.length()) > 64
                || name.getBytes(StandardCharsets.UTF_8).length > 128
                || name.codePoints().anyMatch(c -> Character.isISOControl(c) || Character.getType(c) == Character.FORMAT))
            return "Android 手机";
        return name;
    }
}
