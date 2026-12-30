package net.linzhuo.android;

/**
 * Pure Picture-in-Picture aspect-ratio and eligibility helpers.
 * Android requires PiP aspect ratios to stay within [1/2.39, 2.39/1].
 */
final class PipHelper {
    static final int DEFAULT_NUM = 16;
    static final int DEFAULT_DEN = 9;
    static final int MIN_NUM = 100;
    static final int MIN_DEN = 239;
    static final int MAX_NUM = 239;
    static final int MAX_DEN = 100;

    private PipHelper() {}

    static boolean shouldEnterPip(boolean remoteActive, boolean requestingCapture) {
        return remoteActive && !requestingCapture;
    }

    static int[] clampAspectRatio(int width, int height) {
        if (width <= 0 || height <= 0) {
            return new int[]{DEFAULT_NUM, DEFAULT_DEN};
        }
        long w = width;
        long h = height;
        // Compare w/h against MIN_NUM/MIN_DEN and MAX_NUM/MAX_DEN using exact cross-multiplication.
        if (w * MIN_DEN < h * MIN_NUM) {
            return new int[]{MIN_NUM, MIN_DEN};
        }
        if (w * MAX_DEN > h * MAX_NUM) {
            return new int[]{MAX_NUM, MAX_DEN};
        }
        int g = gcd(width, height);
        return new int[]{width / g, height / g};
    }

    private static int gcd(int a, int b) {
        while (b != 0) {
            int t = a % b;
            a = b;
            b = t;
        }
        return a > 0 ? a : 1;
    }
}
