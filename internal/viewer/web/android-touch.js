// Keep even two full strokes below the Android control channel's 1024-byte limit.
// Each (x, y) is a pair of integers in [0, 10000], relative to the video itself.
const MAX_POINTS = 32;

function appendPoint(path, position) {
  const x = Math.round(position.x * 10000);
  const y = Math.round(position.y * 10000);
  const n = path.length;
  if (n && path[n - 2] === x && path[n - 1] === y) return;
  if (n === MAX_POINTS * 2) {
    // Retain the start and sample the older part of a long swipe more sparsely.
    for (let i = 2; i < n / 2; i += 2) {
      path[i] = path[i * 2];
      path[i + 1] = path[i * 2 + 1];
    }
    path.length = n / 2;
  }
  path.push(x, y);
}

// Collect locally until release. A second finger can still turn a tap into
// local zoom without any input reaching the other phone.
export class AndroidTouch {
  constructor(epoch, time) {
    this.epoch = epoch;
    this.start = time;
    this.fingers = new Map();
    this.cancelled = false;
  }

  down(event, position) {
    if (!position || this.fingers.size >= 2 || this.fingers.has(event.pointerId)) {
      this.cancelled = true;
      return;
    }
    const path = [];
    appendPoint(path, position);
    this.fingers.set(event.pointerId, { x: event.clientX, y: event.clientY, path });
  }

  move(event, position) {
    const finger = this.fingers.get(event.pointerId);
    if (this.cancelled || !finger || !position) return;
    // Ignore small contact jitter when tapping or holding a stationary finger.
    if (finger.path.length === 2 && Math.hypot(event.clientX - finger.x, event.clientY - finger.y) < 4) return;
    appendPoint(finger.path, position);
  }

  finish(epoch, time) {
    if (this.cancelled || !this.fingers.size || !this.epoch || epoch !== this.epoch) return null;
    return {
      type: "android-gesture",
      epoch,
      duration: Math.min(1200, Math.max(50, Math.round(time - this.start))),
      paths: Array.from(this.fingers.values(), finger => finger.path),
    };
  }
}
