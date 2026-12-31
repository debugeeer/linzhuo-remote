package net.linzhuo.android;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

/** One complete gesture bound to the current input grant and display geometry. */
final class AndroidGesture {
    final int duration;
    final int[][] paths;

    private AndroidGesture(int duration, int[][] paths) {
        this.duration = duration;
        this.paths = paths;
    }

    static AndroidGesture parse(JSONObject event, int expectedEpoch) throws JSONException {
        if (expectedEpoch <= 0 || event == null || !"android-gesture".equals(event.opt("type"))) return null;
        if (integer(event.get("epoch"), 1, Integer.MAX_VALUE) != expectedEpoch) return null;
        int duration = integer(event.get("duration"), 50, 1200);
        JSONArray strokes = event.getJSONArray("paths");
        if (strokes.length() < 1 || strokes.length() > 2) return null;
        int[][] paths = new int[strokes.length()][];
        for (int i = 0; i < paths.length; i++) {
            JSONArray coords = strokes.getJSONArray(i);
            int length = coords.length();
            if (length < 2 || length > 64 || length % 2 != 0) return null;
            paths[i] = new int[length];
            for (int j = 0; j < length; j++) {
                paths[i][j] = integer(coords.get(j), 0, 10000);
            }
        }
        return new AndroidGesture(duration, paths);
    }

    // Android's getInt also accepts strings and truncates fractional and oversized numbers.
    private static int integer(Object value, int min, int max) throws JSONException {
        if (!(value instanceof Integer || value instanceof Long)) throw new JSONException("Expected integer");
        long number = ((Number) value).longValue();
        if (number < min || number > max) throw new JSONException("Gesture integer out of range");
        return (int) number;
    }
}
