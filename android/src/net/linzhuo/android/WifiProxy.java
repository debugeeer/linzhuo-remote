package net.linzhuo.android;

import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.ProxyInfo;
import android.net.Uri;
import android.os.SystemClock;
import org.json.JSONObject;

import java.io.IOException;
import java.io.InputStream;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.Proxy;
import java.net.Socket;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import javax.net.ssl.SSLParameters;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.SSLSocketFactory;

/** Read-only system status and a single user-requested, Wi-Fi-bound CONNECT test. */
final class WifiProxy {
    private static final String VERIFY_HOST = "www.example.com";

    private WifiProxy() {}

    static boolean privateIP(String ip) {
        return PeerSignaling.localIPv4(ip) && !ip.startsWith("127.") && !ip.startsWith("169.254.");
    }

    static boolean validPort(int port) {
        return port > 0 && port <= 65535 && (port < 48731 || port > 48735);
    }

    private static Network wifi(ConnectivityManager cm) {
        Network active = cm.getActiveNetwork();
        if (active == null) return null;
        NetworkCapabilities caps = cm.getNetworkCapabilities(active);
        return caps != null && caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
                && !caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN) ? active : null;
    }

    static JSONObject status(ConnectivityManager cm) {
        Network network = wifi(cm);
        if (network == null) return MainActivity.json("state", "unavailable");
        ProxyInfo p = cm.getDefaultProxy();
        if (!network.equals(wifi(cm))) return MainActivity.json("state", "unavailable");
        if (p == null) return MainActivity.json("state", "direct");
        // Never pass PAC URLs, bypass rules or unrelated host names to the page.
        if (!Uri.EMPTY.equals(p.getPacFileUrl())) return MainActivity.json("state", "pac");
        if (!privateIP(p.getHost()) || !validPort(p.getPort())) return MainActivity.json("state", "other");
        return MainActivity.json("state", "manual", "host", p.getHost(), "port", p.getPort());
    }

    private static boolean onLink(ConnectivityManager cm, Network network, InetAddress remote) {
        if (network == null || !network.equals(wifi(cm)) || !(remote instanceof Inet4Address)) return false;
        LinkProperties link = cm.getLinkProperties(network);
        if (link == null) return false;
        int addr = ByteBuffer.wrap(remote.getAddress()).getInt();
        boolean found = false;
        for (LinkAddress local : link.getLinkAddresses()) {
            if (local.getAddress().equals(remote)) return false;
            int bits = local.getPrefixLength();
            if (!(local.getAddress() instanceof Inet4Address) || bits < 1 || bits > 30 ||
                    !privateIP(local.getAddress().getHostAddress())) continue;
            int value = ByteBuffer.wrap(local.getAddress().getAddress()).getInt();
            if (new NearbyDiscovery.Subnet(network, value, bits, true).includes(addr)) found = true;
        }
        return found;
    }

    static PeerSignaling.Result test(ConnectivityManager cm, NearbyDiscovery nearby, String body) {
        try {
            JSONObject req = new JSONObject(body);
            String host = req.getString("host");
            int port = req.opt("port") instanceof Integer ? req.getInt("port") : 0;
            String id = req.optString("deviceId", "");
            if (!privateIP(host) || !validPort(port) || req.length() > (req.has("deviceId") ? 3 : 2)) {
                return PeerSignaling.error(400, "请填写局域网 IPv4 地址和 HTTP 或混合代理端口。");
            }
            if (!id.isEmpty()) {
                NearbyDiscovery.Device peer = nearby.find(id);
                if (peer == null || !host.equals(peer.ip) || port == peer.port) {
                    return PeerSignaling.error(409, "设备或地址已变化，或填写了远控端口。请重新选择。");
                }
            }
            Network network = wifi(cm);
            InetAddress remote = InetAddress.getByName(host); // Strict dotted-decimal address checked above.
            if (!onLink(cm, network, remote)) {
                return PeerSignaling.error(409, "请确认当前网络为 Wi-Fi，代理主机与手机处于同一局域网。");
            }
            long start = SystemClock.elapsedRealtime();
            try (Socket socket = new Socket(Proxy.NO_PROXY)) {
                network.bindSocket(socket);
                socket.connect(new InetSocketAddress(remote, port), 2500);
                socket.setSoTimeout(3500);
                int code = connect(socket);
                if (code == 407) return PeerSignaling.error(409, "代理要求账号认证，当前不支持。");
                if (code != 200) return PeerSignaling.error(409, "请核对 HTTP 或混合端口是否支持 HTTPS CONNECT。");
                SSLSocketFactory tls = (SSLSocketFactory)SSLSocketFactory.getDefault();
                try (SSLSocket secure = (SSLSocket)tls.createSocket(socket, VERIFY_HOST, 443, true)) {
                    SSLParameters parameters = secure.getSSLParameters();
                    parameters.setEndpointIdentificationAlgorithm("HTTPS");
                    secure.setSSLParameters(parameters);
                    secure.setSoTimeout(4500);
                    secure.startHandshake();
                }
            }
            if (!onLink(cm, network, remote)) return PeerSignaling.error(409, "当前 Wi-Fi 已变化，请重试。");
            JSONObject result = status(cm);
            result.put("latencyMs", Math.max(1, SystemClock.elapsedRealtime() - start));
            return new PeerSignaling.Result(200, result.toString());
        } catch (Exception failed) {
            return PeerSignaling.error(409, "代理连接或 HTTPS 证书验证失败。请核对地址、端口与主机的局域网访问权限。");
        }
    }

    // Do not inherit existing proxy credentials or accept a user-selected URL.
    private static int connect(Socket socket) throws IOException {
        String target = VERIFY_HOST + ":443";
        socket.getOutputStream().write(("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n")
                .getBytes(StandardCharsets.US_ASCII));
        InputStream in = socket.getInputStream();
        long until = SystemClock.elapsedRealtime() + 4000;
        byte[] header = new byte[8192];
        int tail = 0;
        for (int i = 0; i < header.length && SystemClock.elapsedRealtime() < until; i++) {
            int b = in.read();
            if (b < 0) break;
            header[i] = (byte)b;
            tail = (tail << 8) | b;
            if (tail == 0x0d0a0d0a) {
                String first = new String(header, 0, i + 1, StandardCharsets.US_ASCII).split("\r\n", 2)[0];
                if (first.matches("HTTP/1\\.[01] [0-9]{3}( .*)?")) return Integer.parseInt(first.substring(9, 12));
                break;
            }
        }
        return 0;
    }
}
