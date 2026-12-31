// Use the connected host's capabilities. The viewer's own OS never selects the controls.
export function mobileTools(info) {
  const phone = info.active && info.hostOS === "android";
  const control = info.active && !info.viewOnly && info.inputSupported !== false;
  const desktop = control && !phone;
  const clipboard = desktop && info.clipboardSupported === true;
  const navigation = phone && control && info.inputSupported === true;
  return {
    phone, desktop, clipboard, navigation,
    copyOnly: clipboard && info.clipboardWriteSupported === true,
    recents: navigation && info.androidRecents === true,
    pinch: navigation && info.androidGestures === true,
    windows: desktop && (info.hostOS === "windows" || info.serviceMode === true),
  };
}
