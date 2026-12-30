package net.linzhuo.android;

import java.util.Arrays;

/** Standalone JDK 17+ unit tests for PipHelper aspect-ratio clamping and eligibility. */
public final class PipHelperTest {
    private static void require(boolean cond, String message) {
        if (!cond) throw new AssertionError(message);
    }

    private static void assertRatio(int w, int h, int wantNum, int wantDen) {
        int[] got = PipHelper.clampAspectRatio(w, h);
        require(got[0] == wantNum && got[1] == wantDen,
            "clampAspectRatio(" + w + "," + h + ") = " + Arrays.toString(got)
                + ", want [" + wantNum + ", " + wantDen + "]");
        double ratio = (double) got[0] / (double) got[1];
        require(ratio >= 1.0 / 2.39 - 1e-9 && ratio <= 2.39 + 1e-9,
            "ratio out of Android bounds: " + ratio);
    }

    public static void main(String[] args) {
        // Invalid/zero dimensions fall back to 16:9.
        assertRatio(0, 0, 16, 9);
        assertRatio(-1920, 1080, 16, 9);
        assertRatio(1920, 0, 16, 9);

        // Common desktop and portrait ratios stay exact and reduced by GCD.
        assertRatio(1920, 1080, 16, 9);
        assertRatio(2560, 1600, 8, 5);
        assertRatio(1600, 1200, 4, 3);
        assertRatio(1080, 1920, 9, 16);
        assertRatio(3440, 1440, 43, 18); // ~2.3889, inside Android max 2.39

        // Ultrawide (> 2.39) clamps to 239/100; ultra-tall (< 1/2.39) clamps to 100/239.
        assertRatio(3840, 1080, 239, 100);
        assertRatio(5120, 1440, 239, 100);
        assertRatio(400, 1200, 100, 239);
        assertRatio(540, 1400, 100, 239);

        // PiP eligibility requires active remote session and no pending MediaProjection dialog.
        require(PipHelper.shouldEnterPip(true, false), "active remote session should allow PiP");
        require(!PipHelper.shouldEnterPip(false, false), "inactive session must not enter PiP");
        require(!PipHelper.shouldEnterPip(true, true), "pending capture consent must not enter PiP");
        require(!PipHelper.shouldEnterPip(false, true), "inactive + requesting must not enter PiP");

        System.out.println("PipHelperTest passed.");
    }
}
