package net.linzhuo.android;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.util.Arrays;

public final class AndroidGestureTest {
    private static JSONObject tap() throws JSONException {
        return new JSONObject("{\"type\":\"android-gesture\",\"epoch\":7,\"duration\":50,\"paths\":[[0,10000]]}");
    }

    private static void reject(JSONObject event, int epoch) {
        try {
            if (AndroidGesture.parse(event, epoch) != null) throw new AssertionError("Accepted " + event);
        } catch (JSONException expected) {
            // Missing fields, invalid types or out-of-range numbers.
        }
    }

    public static void main(String[] args) throws Exception {
        AndroidGesture tap = AndroidGesture.parse(tap(), 7);
        if (tap == null || tap.duration != 50 || !Arrays.deepEquals(tap.paths, new int[][]{{0, 10000}}))
            throw new AssertionError("Tap at the screen boundary");

        JSONArray full = new JSONArray();
        for (int i = 0; i < 32; i++) full.put(i).put(10000 - i);
        JSONObject pinch = tap().put("duration", 1200).put("epoch", Integer.MAX_VALUE)
            .put("paths", new JSONArray().put(new JSONArray("[1,2,3,4]")).put(full));
        AndroidGesture gesture = AndroidGesture.parse(pinch, Integer.MAX_VALUE);
        if (gesture == null || gesture.duration != 1200 || gesture.paths.length != 2 ||
                !Arrays.equals(gesture.paths[0], new int[]{1, 2, 3, 4}) || gesture.paths[1].length != 64 ||
                gesture.paths[1][62] != 31 || gesture.paths[1][63] != 9969)
            throw new AssertionError("Two strokes including a 32-point path");
        full.put(7).put(8);
        reject(pinch, Integer.MAX_VALUE);

        reject(tap(), 8);
        reject(tap().put("epoch", 0), 0);
        reject(tap().put("epoch", -1), -1);
        reject(tap().put("type", "button"), 7);
        for (String key : new String[]{"type", "epoch", "duration", "paths"}) {
            JSONObject missing = tap();
            missing.remove(key);
            reject(missing, 7);
        }
        for (Object epoch : new Object[]{"7", 7.5, 4294967303L, true, JSONObject.NULL})
            reject(tap().put("epoch", epoch), 7);
        for (Object duration : new Object[]{49, 1201, "50", 50.5, 4294967346L, false, JSONObject.NULL})
            reject(tap().put("duration", duration), 7);
        reject(tap().put("paths", "[[1,2]]"), 7);
        for (String paths : new String[]{"[]", "[[]]", "[[1]]", "[[1,2,3]]", "[1,2]", "[null]",
                "[[1,2],[3,4],[5,6]]", "[[1,2],[[3,4]]]", "[[1,2],[0,10001]]", "[[-1,0]]",
                "[[1,2.3]]", "[[\"1\",2]]", "[[null,1]]", "[[0,true]]", "[[0,4294967296]]"})
            reject(tap().put("paths", new JSONArray(paths)), 7);
        System.out.println("Gesture parsing, epoch, path shape and integer bounds passed.");
    }
}
