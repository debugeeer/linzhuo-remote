package net.linzhuo.android;

import android.content.Context;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.wifi.WifiManager;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;
import org.json.JSONTokener;

import java.io.IOException;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.SocketTimeoutException;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.TreeMap;
import java.util.regex.Pattern;

/** IPv4 directed broadcasts compatible with internal/discovery. No credentials are accepted here. */
public final class NearbyDiscovery {
    static final int PORT = 48732, MAX_PACKET = 768;
    static final long INTERVAL = 2000, TTL = 14000;
    private static final Pattern PIN = Pattern.compile("[0-9a-fA-F]{64}");
    private static NearbyDiscovery instance;

    public static synchronized NearbyDiscovery get(Context context) {
        if (instance == null) instance = new NearbyDiscovery(context.getApplicationContext());
        return instance;
    }

    public static final class Device {
        public final String id, name, ip, address, mac;
        public final int port, proxyPort;

        Device(String id, String name, String ip, int port, String mac) {
            this(id, name, ip, port, mac, 0);
        }

        Device(String id, String name, String ip, int port, String mac, int proxyPort) {
            this.id = id;
            this.name = name;
            this.ip = ip;
            this.port = port;
            this.proxyPort = proxyPort;
            this.address = ip + ":" + port;
            this.mac = mac;
        }

        JSONObject json() throws JSONException {
            JSONObject result = new JSONObject().put("id", id).put("name", name).put("address", address);
            if (!mac.isEmpty()) result.put("mac", mac);
            if (proxyPort > 0) result.put("proxyPort", proxyPort);
            return result;
        }
    }

    private static final class Seen {
        final Device device;
        final long time;
        Seen(Device device, long time) { this.device = device; this.time = time; }
    }

    static final class Peers {
        final Map<String, Seen> entries = new HashMap<>();
        boolean expire(long now) { return entries.values().removeIf(s -> now - s.time >= TTL); }
        boolean update(Device peer, long now) {
            boolean changed = expire(now);
            Seen old = entries.get(peer.id);
            if (old == null && entries.size() == 64) return changed;
            entries.put(peer.id, new Seen(peer, now));
            return changed || old == null || !old.device.name.equals(peer.name) ||
                    !old.device.address.equals(peer.address) || !old.device.mac.equals(peer.mac) ||
                    old.device.proxyPort != peer.proxyPort;
        }
    }

    private final ConnectivityManager connectivity;
    private final WifiManager wifi;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Peers peers = new Peers();
    private Runnable listener;
    private boolean notificationPending;
    private Worker worker;
    private Advertisement host;
    private long publication;
    private String problem = "";

    private NearbyDiscovery(Context context) {
        connectivity = context.getSystemService(ConnectivityManager.class);
        wifi = context.getSystemService(WifiManager.class);
    }

    public synchronized void setListener(Runnable changed) {
        listener = changed;
        reconcile();
        notifyUi();
    }

    public synchronized void advertise(String name, String ipv4, int port, String fingerprint, Runnable networkLost) {
        String validName = cleanName(name);
        if (validName == null || !PeerSignaling.localIPv4(ipv4) || ipv4.startsWith("127.") ||
                port < 1 || port > 65535 || fingerprint == null || !PIN.matcher(fingerprint).matches()) {
            throw new IllegalArgumentException("发现广播需要本机局域网 IPv4、端口、设备名称和证书指纹");
        }
        Device device = new Device(fingerprint.toLowerCase(Locale.ROOT), validName, ipv4, port, "");
        publication++;
        host = new Advertisement(device, networkLost);
        peers.entries.remove(device.id);
        reconcile();
        notifyUi();
    }

    public synchronized void stopAdvertising() {
        publication++;
        host = null;
        reconcile();
    }

    public synchronized String error() { return problem; }

    public synchronized Device find(String id) {
        if (peers.expire(SystemClock.elapsedRealtime())) notifyUi();
        Seen seen = peers.entries.get(id);
        return seen == null ? null : seen.device;
    }

    public synchronized JSONArray devices() {
        peers.expire(SystemClock.elapsedRealtime());
        List<Device> sorted = new ArrayList<>();
        for (Seen value : peers.entries.values()) sorted.add(value.device);
        sorted.sort(Comparator.comparing((Device d) -> d.name).thenComparing(d -> d.id));
        JSONArray list = new JSONArray();
        for (Device device : sorted) {
            try { list.put(device.json()); } catch (JSONException impossible) { throw new IllegalStateException(impossible); }
        }
        return list;
    }

    // All state transitions use this monitor. Only the worker opens or reads a socket.
    private void reconcile() {
        if (host != null || listener != null) {
            if (worker == null) {
                worker = new Worker();
                worker.start();
            } else {
                worker.refresh = true;
                notifyAll();
            }
        } else {
            if (worker != null && worker.socket != null) worker.socket.close();
            worker = null;
            peers.entries.clear();
            problem = "";
            notifyAll();
        }
    }

    private void notifyUi() {
        if (notificationPending || listener == null) return;
        notificationPending = true;
        main.post(() -> {
            Runnable changed;
            synchronized (this) { notificationPending = false; changed = listener; }
            if (changed != null) changed.run();
        });
    }

    private static final class Advertisement {
        final Device device;
        final Runnable lost;
        Long network;
        Advertisement(Device device, Runnable lost) { this.device = device; this.lost = lost; }
    }

    static final class Subnet {
        final int local, mask, broadcast;
        final Network network;
        final boolean wireless;
        Subnet(Network network, int local, int bits, boolean wireless) {
            this.network = network;
            this.local = local;
            this.mask = -1 << (32 - bits);
            this.broadcast = local | ~mask;
            this.wireless = wireless;
        }
        boolean includes(int ip) {
            int first = local & mask;
            return privateAddress(ip) && (ip & mask) == first && ip != first && ip != broadcast && ip != local;
        }
    }

    private static int numeric(InetAddress ip) { return ByteBuffer.wrap(ip.getAddress()).getInt(); }
    private static InetAddress address(int ip) throws IOException {
        return InetAddress.getByAddress(ByteBuffer.allocate(4).putInt(ip).array());
    }
    private static boolean privateAddress(int ip) {
        return (ip >>> 24) == 10 || (ip >>> 20) == 0xac1 || (ip >>> 16) == 0xc0a8 || (ip >>> 16) == 0xa9fe;
    }

    private Map<String, Subnet> routes() {
        Map<String, Subnet> result = new TreeMap<>();
        for (Network network : connectivity.getAllNetworks()) {
            NetworkCapabilities caps = connectivity.getNetworkCapabilities(network);
            if (caps == null || caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) continue;
            boolean wireless = caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI);
            if (!wireless && !caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)) continue;
            LinkProperties link = connectivity.getLinkProperties(network);
            if (link == null) continue;
            for (LinkAddress addr : link.getLinkAddresses()) {
                int bits = addr.getPrefixLength();
                if (!(addr.getAddress() instanceof Inet4Address) || bits < 1 || bits > 30) continue;
                int ip = numeric(addr.getAddress());
                Subnet scope = new Subnet(network, ip, bits, wireless);
                if (!privateAddress(ip) || !privateAddress(scope.broadcast)) continue;
                result.put(network.getNetworkHandle() + "/" + ip + "/" + bits, scope);
            }
        }
        return result;
    }

    private final class Worker extends Thread {
        DatagramSocket socket;
        boolean refresh = true;
        Map<String, Subnet> scopes = new TreeMap<>();
        WifiManager.MulticastLock multicast;

        Worker() { super("linzhuo-nearby"); }

        @Override public void run() {
            byte[] buffer = new byte[MAX_PACKET + 1]; // Detect oversize datagrams even when truncated.
            DatagramPacket datagram = new DatagramPacket(buffer, buffer.length);
            long next = 0;
            try {
                while (true) {
                    boolean scan;
                    synchronized (NearbyDiscovery.this) {
                        if (worker != this) return;
                        scan = refresh || SystemClock.elapsedRealtime() >= next;
                        refresh = false;
                    }
                    if (scan) {
                        next = SystemClock.elapsedRealtime() + INTERVAL;
                        tick();
                    }
                    DatagramSocket input;
                    synchronized (NearbyDiscovery.this) {
                        if (worker != this) return;
                        input = socket;
                        if (input == null) {
                            NearbyDiscovery.this.wait(300);
                            continue;
                        }
                    }
                    try {
                        datagram.setLength(buffer.length);
                        input.receive(datagram);
                        if (!(datagram.getAddress() instanceof Inet4Address)) continue;
                        int ip = numeric(datagram.getAddress());
                        boolean local = false;
                        for (Subnet scope : scopes.values()) if (scope.includes(ip)) { local = true; break; }
                        if (!local) continue;
                        Device peer = decode(buffer, datagram.getLength(), datagram.getAddress());
                        synchronized (NearbyDiscovery.this) {
                            if (worker == this && peer != null && (host == null || !host.device.id.equals(peer.id))
                                    && peers.update(peer, SystemClock.elapsedRealtime())) notifyUi();
                        }
                    } catch (SocketTimeoutException idle) {
                        // Recheck lifecycle, expiry and routes even when no announcements arrive.
                    } catch (IOException unavailable) {
                        input.close();
                        synchronized (NearbyDiscovery.this) { if (socket == input) socket = null; }
                    }
                }
            } catch (InterruptedException stopped) {
                Thread.currentThread().interrupt();
            } finally {
                if (socket != null) socket.close();
                releaseLock();
            }
        }

        private void tick() {
            Map<String, Subnet> current;
            try { current = routes(); } catch (RuntimeException unavailable) { current = new TreeMap<>(); }
            if (current.values().stream().anyMatch(s -> s.wireless)) acquireLock(); else releaseLock();
            String message = "";
            if (current.isEmpty()) {
                message = "请连接可互通的 Wi-Fi 或有线局域网";
                synchronized (NearbyDiscovery.this) {
                    if (socket != null) { socket.close(); socket = null; }
                }
            } else if (socket == null) {
                DatagramSocket candidate = null;
                try {
                    candidate = new DatagramSocket(null);
                    candidate.setSoTimeout(300);
                    candidate.bind(new InetSocketAddress(address(0), PORT));
                    synchronized (NearbyDiscovery.this) {
                        if (worker != this) { candidate.close(); return; }
                        socket = candidate;
                    }
                } catch (IOException | SecurityException unavailable) {
                    if (candidate != null) candidate.close();
                    message = "无法监听附近设备广播，可使用配对链接连接";
                }
            }
            Advertisement publish;
            Subnet destination = null;
            synchronized (NearbyDiscovery.this) {
                if (worker != this) return;
                boolean changed = !current.keySet().equals(scopes.keySet());
                if (changed) peers.entries.clear();
                scopes = current;
                boolean expired = peers.expire(SystemClock.elapsedRealtime());
                if (changed || expired || !problem.equals(message)) notifyUi();
                problem = message;
                publish = host;
                if (publish == null) return;
                for (Subnet scope : scopes.values()) {
                    try {
                        if (address(scope.local).getHostAddress().equals(publish.device.ip) &&
                                (publish.network == null || publish.network == scope.network.getNetworkHandle())) {
                            destination = scope;
                            publish.network = scope.network.getNetworkHandle();
                            break;
                        }
                    } catch (IOException impossible) { throw new IllegalStateException(impossible); }
                }
                if (destination == null) {
                    host = null;
                    final long lost = publication;
                    if (publish.lost != null) main.post(() -> {
                        synchronized (NearbyDiscovery.this) { if (publication != lost) return; }
                        publish.lost.run();
                    });
                    reconcile();
                    return;
                }
            }
            try (DatagramSocket sender = new DatagramSocket(null)) {
                destination.network.bindSocket(sender);
                sender.setBroadcast(true);
                sender.bind(new InetSocketAddress(address(destination.local), 0));
                byte[] data = encode(publish.device);
                DatagramPacket packet = new DatagramPacket(data, data.length, address(destination.broadcast), PORT);
                synchronized (NearbyDiscovery.this) {
                    if (worker == this && host == publish) sender.send(packet);
                }
            } catch (IOException | JSONException | SecurityException unavailable) {
                // A changed interface can disappear during send. Re-evaluate it on the next tick.
            }
        }

        private void acquireLock() {
            if (multicast != null || wifi == null) return;
            try {
                WifiManager.MulticastLock lock = wifi.createMulticastLock("linzhuo-nearby");
                lock.setReferenceCounted(false);
                lock.acquire();
                multicast = lock;
            } catch (SecurityException unavailable) { /* Some interfaces still deliver broadcasts without a lock. */ }
        }
        private void releaseLock() {
            if (multicast != null) {
                multicast.release();
                multicast = null;
            }
        }
    }

    static byte[] encode(Device device) throws JSONException {
        return new JSONObject().put("protocol", "lanremote").put("version", 1).put("name", device.name)
                .put("fingerprint", device.id).put("port", device.port).toString().getBytes(StandardCharsets.UTF_8);
    }

    static Device decode(byte[] packet, int count, InetAddress source) {
        if (!(source instanceof Inet4Address) || !privateAddress(numeric(source)) ||
                count <= 0 || count > MAX_PACKET || count > packet.length) return null;
        try {
            String raw = StandardCharsets.UTF_8.newDecoder().decode(ByteBuffer.wrap(packet, 0, count)).toString();
            JSONTokener reader = new JSONTokener(raw);
            Object value = reader.nextValue();
            if (!(value instanceof JSONObject) || reader.nextClean() != 0) return null;
            JSONObject msg = (JSONObject) value;
            if (!"lanremote".equals(msg.opt("protocol")) || !Integer.valueOf(1).equals(msg.opt("version")) ||
                    !(msg.opt("name") instanceof String) || !(msg.opt("fingerprint") instanceof String) ||
                    !(msg.opt("port") instanceof Integer)) return null;
            int port = msg.getInt("port");
            String name = cleanName(msg.getString("name"));
            String pin = msg.getString("fingerprint");
            if (port < 1 || port > 65535 || name == null || !PIN.matcher(pin).matches()) return null;
            String mac = msg.optString("mac", "").toLowerCase(Locale.ROOT).replace('-', ':');
            if (!mac.matches("[0-9a-f]{2}(:[0-9a-f]{2}){5}") || mac.equals("00:00:00:00:00:00") ||
                    (Integer.parseInt(mac.substring(0, 2), 16) & 1) != 0) mac = "";
            int proxy = msg.opt("proxyPort") instanceof Integer ? msg.getInt("proxyPort") : 0;
            if (proxy == port || proxy < 1 || proxy > 65535 || (proxy >= 48731 && proxy <= 48735)) proxy = 0;
            return new Device(pin.toLowerCase(Locale.ROOT), name, source.getHostAddress(), port, mac, proxy);
        } catch (CharacterCodingException | JSONException invalid) {
            return null;
        }
    }

    static String cleanName(String raw) {
        if (raw == null) return null;
        String value = raw.replaceAll("^[\\p{Z}\\s\\u0085]+|[\\p{Z}\\s\\u0085]+$", "");
        if (value.isEmpty() || value.codePointCount(0, value.length()) > 64) return null;
        for (int i = 0; i < value.length();) {
            int cp = value.codePointAt(i), type = Character.getType(cp);
            if (Character.isISOControl(cp) || type == Character.FORMAT || type == Character.SURROGATE) return null;
            i += Character.charCount(cp);
        }
        return value;
    }
}
