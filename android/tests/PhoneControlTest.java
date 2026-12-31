package net.linzhuo.android;

public final class PhoneControlTest {
    private static void require(boolean condition, String reason) {
        if (!condition) throw new AssertionError(reason);
    }

    public static void main(String[] args) {
        PhoneControl readOnly = new PhoneControl(false);
        readOnly.captureSize(1080, 2400, true);
        require(!readOnly.allows(1080, 2400, true), "view-only share accepted input");

        PhoneControl phone = new PhoneControl(true);
        phone.captureSize(1080, 2400, false);
        require(!phone.allows(1080, 2400, true), "projection not confirmed");
        phone.captureSize(1080, 2400, true);
        require(phone.allows(1080, 2400, true), "full display");

        // The projection callback arrives first on one rotation, the display callback first on the next.
        phone.captureSize(2400, 1080, true);
        require(!phone.allows(1080, 2400, true), "old display, new projection");
        require(phone.allows(2400, 1080, true), "display caught up");
        require(!phone.allows(1080, 2400, true), "new display, old projection");
        phone.captureSize(1080, 2400, true);
        require(phone.allows(1080, 2400, true), "projection caught up");
        phone.setVisible(false);
        require(!phone.allows(1080, 2400, true), "hidden content");
        phone.setVisible(true);
        require(!phone.allows(1080, 2400, false), "accessibility missing");
        require(phone.allows(1080, 2400, true), "visible again");
        phone.revoke();
        phone.captureSize(2400, 1080, true);
        require(!phone.requested() && !phone.allows(2400, 1080, true), "revocation must last until a new share");
        System.out.println("Phone control consent, display rotation, visibility and revocation passed.");
    }
}
