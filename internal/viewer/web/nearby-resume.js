const defaultKey = "linzhuo.android.nearbyResume.v1";
const waits = [1200, 4000, 12000];
const fingerprint = /^[a-f0-9]{64}$/;

// Remember a verified peer, never its short-lived grant or its current IP address.
export class NearbyResume {
  constructor(storage, request, visible, clock = globalThis, storageKey = defaultKey) {
    this.storage = storage;
    this.request = request;
    this.visible = visible;
    this.clock = clock;
    this.storageKey = storageKey;
    try { this.id = storage.getItem(storageKey) || ""; } catch { this.id = ""; }
    if (!fingerprint.test(this.id)) this.id = "";
    this.devices = [];
    this.attempts = 0;
    this.waiting = false;
    this.timer = 0;
  }
  clearTimer() {
    this.clock.clearTimeout(this.timer);
    this.timer = 0;
  }
  forget() {
    this.clearTimer();
    this.id = "";
    this.waiting = false;
    this.attempts = 0;
    try { this.storage.removeItem(this.storageKey); } catch {}
  }
  connected(id) {
    if (!fingerprint.test(id)) return;
    this.clearTimer();
    this.id = id;
    this.waiting = true;
    this.attempts = 0;
    try { this.storage.setItem(this.storageKey, id); } catch {}
  }
  lost(id, status) {
    if (!id || id !== this.id) return;
    if (status === 403 || status === 499 || this.attempts >= waits.length) {
      this.forget();
      return;
    }
    this.waiting = false;
    this.seen(this.devices);
  }
  seen(devices) {
    this.devices = devices;
    if (!this.id || this.waiting || this.timer || !this.visible() || !devices.some(d => d.id === this.id)) return;
    this.timer = this.clock.setTimeout(() => {
      this.timer = 0;
      if (!this.visible() || !this.devices.some(d => d.id === this.id)) return;
      this.waiting = true;
      this.attempts++;
      if (!this.request(this.id)) {
        this.waiting = false;
        this.attempts--;
      }
    }, waits[this.attempts]);
  }
}
