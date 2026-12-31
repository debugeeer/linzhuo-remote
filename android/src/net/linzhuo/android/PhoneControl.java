package net.linzhuo.android;

/** One owner's grant for one screen share. Only revocation can come from outside the RTC executor. */
final class PhoneControl {
    private volatile boolean requested;
    private boolean sizeKnown;
    private boolean visible = true;
    private int width, height;

    PhoneControl(boolean requested) { this.requested = requested; }
    boolean requested() { return requested; }
    void revoke() { requested = false; }
    void setVisible(boolean visible) { this.visible = visible; }

    void captureSize(int width, int height, boolean confirmed) {
        this.width = width;
        this.height = height;
        sizeKnown = confirmed;
    }

    // Projection and display callbacks can arrive in either order during rotation.
    boolean allows(int displayWidth, int displayHeight, boolean accessibility) {
        return requested && accessibility && visible && sizeKnown && width >= 2 && height >= 2
            && width == displayWidth && height == displayHeight;
    }
}
