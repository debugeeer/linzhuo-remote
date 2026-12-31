const header = document.getElementById("site-header");
const heroCta = document.getElementById("hero-primary-cta");
const heroMetaRelease = document.getElementById("hero-meta-release");
const platformList = document.querySelector(".platform-tabs");
const platformTabs = platformList ? Array.from(platformList.querySelectorAll("a")) : [];
const platformPanels = platformTabs.map(tab => document.getElementById(tab.hash.slice(1)));

const DOWNLOAD_BASE = "https://yl.zj-ai.cn/linzhuo/downloads/";
const DESKTOP_VERSION = "2.0.0";
const WINDOWS_VERSION = "2.0.0";
const MACOS_VERSION = "2.0.0";
const ANDROID_VERSION = "0.4.0";
const IOS_VERSION = "0.1.1";
const ANDROID_APK_URL = "https://github.com/manibookmark/linzhuo-remote/releases/download/android-v0.4.0/Linzhuo-android-0.4.0.apk";
const IS_EN = (document.documentElement.lang || "").toLowerCase().startsWith("en");

function syncHeaderScroll() {
  if (!header) return;
  header.classList.toggle("is-scrolled", window.scrollY > 12);
}

function normalizeLinuxArch(raw, bits) {
  const value = (raw || "").toLowerCase();
  if (bits === "32") return null;
  if (/loongarch64|loong64/.test(value)) return "loong64";
  if (/aarch64|arm64/.test(value) || (value === "arm" && bits === "64")) return "arm64";
  if (/mips64el|mips64le/.test(value)) return "mips64le";
  if (/riscv64/.test(value)) return "riscv64";
  if (/x86_64|amd64|\bx64\b/.test(value) || (value === "x86" && bits === "64")) return "amd64";
  return null;
}

function detectLinuxPackage(ua) {
  if (/\b(?:Fedora|Red Hat|RHEL|CentOS|Rocky|Alma|openEuler|SUSE)\b/i.test(ua)) {
    return { ext: "rpm", label: "RPM" };
  }
  if (/\b(?:UOS|UnionTech|Arch|Manjaro|Alpine)\b/i.test(ua)) {
    return { ext: "tar.gz", label: "便携包" };
  }
  if (/\b(?:Deepin|Kylin|Mint)\b/i.test(ua)) return { ext: "deb", label: "DEB" };
  return null;
}

function detectEnvironment() {
  const platform = navigator.userAgentData?.platform || navigator.platform || "";
  const ua = navigator.userAgent || "";
  const combined = platform + " " + ua;
  const touchPoints = navigator.maxTouchPoints || 0;

  const isIpadDesktop = /Mac/i.test(platform) && touchPoints > 1 && "ontouchend" in document && /Safari/i.test(ua) && !/Chrome|Chromium|Edg|Firefox/i.test(ua);

  let os = "windows";
  if (/HarmonyOS|OpenHarmony/i.test(combined)) {
    os = "harmony";
  } else if (/Android/i.test(combined)) {
    os = "android";
  } else if (/iPhone|iPad|iPod/i.test(combined) || isIpadDesktop) {
    os = "ios";
  } else if (/Mac/i.test(combined)) {
    os = "macos";
  } else if (/Win/i.test(combined)) {
    os = "windows";
  } else if (/Linux|X11/i.test(combined)) {
    os = "linux";
  }

  return {
    os,
    linuxArch: normalizeLinuxArch(combined),
    linuxPkg: detectLinuxPackage(ua),
    linuxOnline: /\b(?:Ubuntu[ /-]+(?:24\.04|26\.04)|Debian[ /-]+13)\b/i.test(ua)
      && !/Mint|Deepin|Kylin|UnionTech|UOS/i.test(ua)
  };
}

function configureDownloadsForEnv(env) {
  if (!heroCta) return;
  let linux = IS_EN
    ? {
        label: "Choose Linux Package",
        href: "#linux",
        meta: `Signed APT script for Ubuntu 24.04 / 26.04 & Debian 13 · 5 CPU architectures (v${DESKTOP_VERSION})`
      }
    : {
        label: "选择 Linux 安装方式",
        href: "#linux",
        meta: `Ubuntu 24.04 / 26.04、Debian 13 可联网安装 · 5 种架构（v${DESKTOP_VERSION}）`
      };
  if (env.linuxOnline && ["amd64", "arm64"].includes(env.linuxArch)) {
    linux = IS_EN
      ? {
          label: "Download Linux Installer Script",
          href: DOWNLOAD_BASE + "linzhuo-linux-install.sh",
          meta: `Ubuntu 24.04 / 26.04, Debian 13 · ${env.linuxArch} · Signed APT auto-updates (v${DESKTOP_VERSION})`
        }
      : {
          label: "下载 Linux 联网安装脚本",
          href: DOWNLOAD_BASE + "linzhuo-linux-install.sh",
          meta: `Ubuntu 24.04 / 26.04、Debian 13 · ${env.linuxArch} · 签名 APT 自动更新（v${DESKTOP_VERSION}）`
        };
  } else if (env.linuxPkg && env.linuxArch) {
    const pkgLabel = IS_EN && env.linuxPkg.ext === "tar.gz" ? "Portable tar.gz" : env.linuxPkg.label;
    linux = IS_EN
      ? {
          label: `Download Linux (${env.linuxArch} ${pkgLabel})`,
          href: `${DOWNLOAD_BASE}Linzhuo-${DESKTOP_VERSION}-linux-${env.linuxArch}.${env.linuxPkg.ext}`,
          meta: `Detected Linux (${env.linuxArch}) · Desktop v${DESKTOP_VERSION}`
        }
      : {
          label: `下载 Linux 版（${env.linuxArch} ${env.linuxPkg.label}）`,
          href: `${DOWNLOAD_BASE}Linzhuo-${DESKTOP_VERSION}-linux-${env.linuxArch}.${env.linuxPkg.ext}`,
          meta: `已识别 Linux（${env.linuxArch}）· 桌面版 v${DESKTOP_VERSION}`
        };
  }
  const presets = IS_EN
    ? {
        windows: {
          label: "Download Windows Online Installer",
          href: `${DOWNLOAD_BASE}Linzhuo-${WINDOWS_VERSION}-windows-online-setup.exe`,
          meta: `Windows 10 / 11 (x64 / x86) v${WINDOWS_VERSION} · Windows 7 SP1 preview`
        },
        macos: {
          label: "Download macOS Universal",
          href: `${DOWNLOAD_BASE}Linzhuo-${MACOS_VERSION}-macos-universal.dmg`,
          meta: `Detected macOS · Apple Silicon & Intel Universal (v${MACOS_VERSION})`
        },
        linux,
        android: {
          label: "Download Android APK",
          href: ANDROID_APK_URL,
          meta: `Detected Android · Universal APK (v${ANDROID_VERSION}) · No account or USB debugging`
        },
        ios: {
          label: "View iOS / iPadOS Install Guide",
          href: "#ios",
          meta: `Detected iOS / iPadOS · Preview v${IOS_VERSION} (TrollStore / Sideload)`
        },
        harmony: {
          label: "View HarmonyOS Invite Test",
          href: "#harmony",
          meta: "Detected HarmonyOS · Phone v0.1.1 AppGallery Invite Test"
        }
      }
    : {
        windows: {
          label: "下载 Windows 联网安装器",
          href: `${DOWNLOAD_BASE}Linzhuo-${WINDOWS_VERSION}-windows-online-setup.exe`,
          meta: `Windows 10 / 11（x64 / x86）正式版 v${WINDOWS_VERSION} · Windows 7 SP1 兼容预览版`
        },
        macos: {
          label: "下载 macOS 通用版",
          href: `${DOWNLOAD_BASE}Linzhuo-${MACOS_VERSION}-macos-universal.dmg`,
          meta: `已识别 macOS · Apple 芯片与 Intel 通用（v${MACOS_VERSION}）· MIT 开源协议`
        },
        linux,
        android: {
          label: "下载 Android APK",
          href: ANDROID_APK_URL,
          meta: `已识别 Android · 通用 APK（v${ANDROID_VERSION}）· 免账号免 USB 调试`
        },
        ios: {
          label: "查看 iOS / iPadOS 安装方法",
          href: "#ios",
          meta: `已识别 iOS / iPadOS · 主控端预览测试 v${IOS_VERSION}（巨魔永久安装 / 自签安装）`
        },
        harmony: {
          label: "查看鸿蒙手机版试用方式",
          href: "#harmony",
          meta: "已识别 HarmonyOS · 手机版 v0.1.1 华为应用市场邀请测试"
        }
      };
  const chosen = presets[env.os] || presets.windows;
  heroCta.href = chosen.href;
  heroCta.innerHTML = `${chosen.label} <span aria-hidden="true">↓</span>`;
  if (heroMetaRelease) {
    heroMetaRelease.textContent = chosen.meta;
  }
}

function wireTabGroup(tabs, panels, onUserSelect) {
  function select(index, options = {}) {
    const { focusTab = false, userAction = false } = options;
    if (index < 0 || index >= tabs.length) return;
    tabs.forEach((tab, i) => {
      const active = i === index;
      tab.setAttribute("aria-selected", String(active));
      tab.tabIndex = active ? 0 : -1;
      if (panels[i]) panels[i].hidden = !active;
    });
    if (userAction && onUserSelect) onUserSelect(index);
    if (focusTab) tabs[index].focus();
  }

  tabs.forEach((tab, index) => {
    tab.addEventListener("click", event => {
      if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      if (tab.tagName === "A") event.preventDefault();
      select(index, { focusTab: false, userAction: true });
    });
    tab.addEventListener("keydown", event => {
      const nextMap = {
        ArrowRight: (index + 1) % tabs.length,
        ArrowLeft: (index + tabs.length - 1) % tabs.length,
        Home: 0,
        End: tabs.length - 1
      };
      if (!Object.hasOwn(nextMap, event.key)) return;
      event.preventDefault();
      select(nextMap[event.key], { focusTab: true, userAction: true });
    });
  });

  return select;
}

// 1. Scroll header polish + Compact bottom-nav scroll spy
syncHeaderScroll();
window.addEventListener("scroll", syncHeaderScroll, { passive: true });

const bottomNavLinks = Array.from(document.querySelectorAll(".bottom-nav a[data-nav-target]"));
const spySections = ["download", "features", "security", "faq"]
  .map(id => document.getElementById(id))
  .filter(Boolean);

function syncActiveNav() {
  if (!bottomNavLinks.length) return;
  let activeId = "top";
  const threshold = Math.max(120, window.innerHeight * 0.28);
  for (const section of spySections) {
    if (section.getBoundingClientRect().top <= threshold) {
      activeId = section.id;
    }
  }
  bottomNavLinks.forEach(link => {
    if (link.dataset.navTarget === activeId) {
      link.setAttribute("aria-current", "location");
    } else {
      link.removeAttribute("aria-current");
    }
  });
}

if (bottomNavLinks.length) {
  syncActiveNav();
  window.addEventListener("scroll", syncActiveNav, { passive: true });
}

// 2. Interactive 90s promo video player + chapter jump strip
const videoFrame = document.getElementById("promo-video-frame");
const promoVideo = document.getElementById("promo-video");
const promoOverlay = document.getElementById("promo-play-overlay");
const chapterButtons = Array.from(document.querySelectorAll(".chapter-btn[data-seek]"));

if (promoVideo && videoFrame) {
  promoVideo.controls = false;
  const chapters = chapterButtons
    .map(btn => ({ btn, sec: Number(btn.dataset.seek) || 0 }))
    .sort((a, b) => a.sec - b.sec);

  function setActiveChapter(activeBtn) {
    chapterButtons.forEach(btn => {
      const isActive = btn === activeBtn;
      btn.classList.toggle("is-active", isActive);
      btn.setAttribute("aria-pressed", String(isActive));
    });
  }

  function applySeek(targetSec) {
    try {
      promoVideo.currentTime = targetSec;
    } catch (_) {}
  }

  function startPlayback(seekSeconds) {
    promoVideo.controls = true;
    promoVideo.preload = "auto";
    videoFrame.classList.add("is-playing");
    const run = () => {
      if (typeof seekSeconds === "number" && Number.isFinite(seekSeconds)) {
        applySeek(seekSeconds);
        promoVideo.addEventListener("canplay", () => {
          if (Math.abs(promoVideo.currentTime - seekSeconds) > 1.5) {
            applySeek(seekSeconds);
          }
        }, { once: true });
      }
      const p = promoVideo.play();
      if (p && typeof p.catch === "function") p.catch(() => {});
    };

    if (typeof seekSeconds === "number" && promoVideo.readyState < 1) {
      promoVideo.addEventListener("loadedmetadata", run, { once: true });
      promoVideo.load();
    } else {
      run();
    }
  }

  if (promoOverlay) {
    promoOverlay.addEventListener("click", () => startPlayback());
  }

  promoVideo.addEventListener("play", () => {
    promoVideo.controls = true;
    videoFrame.classList.add("is-playing");
  });

  promoVideo.addEventListener("ended", () => {
    promoVideo.controls = false;
    videoFrame.classList.remove("is-playing");
    setActiveChapter(null);
  });

  promoVideo.addEventListener("timeupdate", () => {
    const t = promoVideo.currentTime;
    let current = null;
    for (const ch of chapters) {
      if (t + 0.25 >= ch.sec) current = ch.btn;
    }
    setActiveChapter(current);
  });

  chapterButtons.forEach(btn => {
    btn.addEventListener("click", () => {
      const sec = Number(btn.dataset.seek) || 0;
      setActiveChapter(btn);
      startPlayback(sec);
    });
  });

  document.querySelectorAll("[data-watch-promo]").forEach(trigger => {
    trigger.addEventListener("click", event => {
      event.preventDefault();
      videoFrame.scrollIntoView({ behavior: "smooth", block: "center" });
      startPlayback(0);
    });
  });
}

// 3. Reference table tabs (quality presets vs shortcuts)
const refTabs = Array.from(document.querySelectorAll(".segmented-mini [role='tab']"));
const refPanels = refTabs.map(tab => document.getElementById(tab.getAttribute("aria-controls")));
wireTabGroup(refTabs, refPanels);

// 4. Download platform tabs + explicit hash routing
let selectPlatform = () => {};
if (platformList && platformTabs.length) {
  platformList.setAttribute("role", "tablist");
  platformTabs.forEach((tab, i) => {
    tab.setAttribute("role", "tab");
    if (platformPanels[i]) {
      tab.setAttribute("aria-controls", platformPanels[i].id);
      platformPanels[i].setAttribute("role", "tabpanel");
    }
  });
  selectPlatform = wireTabGroup(platformTabs, platformPanels, index => {
    const hash = platformTabs[index].hash;
    if (hash && location.hash !== hash) {
      history.replaceState(null, "", hash);
    }
  });
}

function followHash(hashValue, shouldScroll) {
  const id = (hashValue || "").replace(/^#/, "");
  if (!id) return;
  const target = document.getElementById(id);
  if (!target) return;

  const panelIndex = platformPanels.indexOf(target);
  if (panelIndex !== -1) {
    selectPlatform(panelIndex, { userAction: false });
    if (shouldScroll) {
      document.getElementById("download")?.scrollIntoView({ block: "start" });
    }
    return;
  }

  if (target.matches("details")) {
    target.open = true;
    if (shouldScroll) target.scrollIntoView({ block: "start" });
  }
}

const initialHash = location.hash;
const detectedEnv = detectEnvironment();
configureDownloadsForEnv(detectedEnv);

if (detectedEnv.os === "linux" && typeof navigator.userAgentData?.getHighEntropyValues === "function") {
  navigator.userAgentData.getHighEntropyValues(["architecture", "bitness"]).then(hints => {
    if (!hints?.architecture) return;
    const refined = normalizeLinuxArch(hints.architecture, hints.bitness);
    if ((refined || hints.bitness === "32") && refined !== detectedEnv.linuxArch) {
      detectedEnv.linuxArch = refined;
      configureDownloadsForEnv(detectedEnv);
    }
  }).catch(() => {});
}

const defaultPlatformIndex = platformPanels.findIndex(panel => panel?.id === detectedEnv.os);
selectPlatform(defaultPlatformIndex !== -1 ? defaultPlatformIndex : 0, { userAction: false });

if (initialHash) {
  followHash(initialHash, true);
}

window.addEventListener("hashchange", () => followHash(location.hash, true));

document.addEventListener("click", event => {
  const link = event.target.closest("a[href^='#']");
  if (!link || platformTabs.includes(link)) return;
  const id = link.getAttribute("href").slice(1);
  const target = document.getElementById(id);
  if (!target) return;

  const panelIndex = platformPanels.indexOf(target);
  if (panelIndex !== -1) {
    event.preventDefault();
    selectPlatform(panelIndex, { userAction: true });
    document.getElementById("download")?.scrollIntoView({ block: "start" });
    return;
  }

  if (target.matches("details")) {
    target.open = true;
  }
});
