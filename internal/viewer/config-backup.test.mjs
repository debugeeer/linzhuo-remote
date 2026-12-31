import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

import {
  ALLOWLISTED_STORAGE_KEYS,
  CONFIG_BACKUP_SCHEMA,
  MAX_CONFIG_BACKUP_BYTES,
  applyConfigBackup,
  assertNoSecretsInExport,
  buildConfigBackup,
  buildConfigBackupFilename,
  formatConfigBackupSummary,
  mountConfigBackup,
  parseAndValidateConfigBackup,
} from "./web/config-backup.js";
import { parseDeviceLibrary } from "./web/device-library.js";

const here = dirname(fileURLToPath(import.meta.url));

function createMemoryStorage(initial = {}) {
  const map = new Map(Object.entries(initial));
  return {
    _map: map,
    getItem(k) {
      return map.has(k) ? map.get(k) : null;
    },
    setItem(k, v) {
      map.set(String(k), String(v));
    },
    removeItem(k) {
      map.delete(String(k));
    },
    keys() {
      return [...map.keys()];
    },
  };
}

function createMockElement(tag = "div", extra = {}) {
  const listeners = new Map();
  const attrs = new Map();
  return {
    tagName: tag.toUpperCase(),
    hidden: false,
    disabled: false,
    textContent: "",
    value: "",
    files: [],
    dataset: {},
    style: {},
    clicked: 0,
    focused: 0,
    addEventListener(type, fn) {
      if (!listeners.has(type)) listeners.set(type, []);
      listeners.get(type).push(fn);
    },
    async dispatch(type, event = {}) {
      for (const fn of listeners.get(type) || []) {
        await fn(event);
      }
    },
    click() {
      this.clicked += 1;
      for (const fn of listeners.get("click") || []) {
        fn({});
      }
    },
    focus() {
      this.focused += 1;
    },
    setAttribute(name, value) {
      attrs.set(name, String(value));
    },
    getAttribute(name) {
      return attrs.has(name) ? attrs.get(name) : null;
    },
    ...extra,
  };
}

test("export and import roundtrip preserves all non-secret preferences accurately", () => {
  const idA = "a".repeat(64);
  const idB = "b".repeat(64);
  const sourceStorage = createMemoryStorage({
    [ALLOWLISTED_STORAGE_KEYS.theme]: "dark",
    [ALLOWLISTED_STORAGE_KEYS.lang]: "en",
    [ALLOWLISTED_STORAGE_KEYS.deskWallDensity]: "compact",
    [ALLOWLISTED_STORAGE_KEYS.hudPinned]: "1",
    [ALLOWLISTED_STORAGE_KEYS.preset]: "qhd",
    [ALLOWLISTED_STORAGE_KEYS.preferH265]: "1",
    [ALLOWLISTED_STORAGE_KEYS.prefer444]: "1",
    [ALLOWLISTED_STORAGE_KEYS.displayScale]: "125",
    [ALLOWLISTED_STORAGE_KEYS.displayResolutions]: JSON.stringify({
      [`${idA}:0`]: { width: 2560, height: 1440, hz: 120, autoApply: true },
    }),
    [ALLOWLISTED_STORAGE_KEYS.voiceInput]: "off",
    [ALLOWLISTED_STORAGE_KEYS.hostMute]: "1",
    [ALLOWLISTED_STORAGE_KEYS.audioDevices]: JSON.stringify({
      inputDeviceId: "mic-usb-studio",
      outputDeviceId: "speaker-desk-dac",
    }),
    [ALLOWLISTED_STORAGE_KEYS.crossOSKeymap]: "habit",
    [ALLOWLISTED_STORAGE_KEYS.crossOSWheelInvert]: "1",
    [ALLOWLISTED_STORAGE_KEYS.shortcuts]: JSON.stringify({
      fullscreen: { code: "F10", ctrl: false, alt: false, shift: false, meta: false },
      prev: { code: "BracketLeft", ctrl: true, alt: true, shift: false, meta: false },
      next: { code: "BracketRight", ctrl: true, alt: true, shift: false, meta: false },
    }),
    [ALLOWLISTED_STORAGE_KEYS.deviceGroups]: JSON.stringify(["办公室", "渲染集群"]),
    [ALLOWLISTED_STORAGE_KEYS.deviceAliases]: JSON.stringify({
      [`id:${idA}`]: "主力工作站",
      "mac:02:11:22:33:44:55": "客厅 Mac mini",
    }),
    [ALLOWLISTED_STORAGE_KEYS.deviceLibrary]: JSON.stringify([
      {
        id: idA,
        name: "WORKSTATION-PC",
        mac: "02:aa:bb:cc:dd:ee",
        address: "192.168.1.20:48733",
        last: 1730000000000,
        group: "办公室",
        pin: true,
        favorite: true,
        hidden: false,
      },
      {
        id: idB,
        name: "GPU-NODE-02",
        mac: "",
        address: "",
        last: 0,
        group: "渲染集群",
        pin: false,
        favorite: false,
        hidden: true,
      },
    ]),
    [ALLOWLISTED_STORAGE_KEYS.terminalSnippets]: JSON.stringify([
      { id: "s1", name: "GPU 状态", command: "nvidia-smi" },
      { id: "s2", name: "磁盘空间", command: "df -h" },
      { id: "s3", name: "容器列表", command: "docker ps" },
    ]),
    [ALLOWLISTED_STORAGE_KEYS.tunnelTemplates]: JSON.stringify([
      { label: "ComfyUI", localPort: 8188, remotePort: 8188, deviceName: "主力工作站" },
    ]),
  });

  const backup = buildConfigBackup(sourceStorage, {
    appVersion: "v1.0.120",
    exportedAt: "2026-12-31T08:30:00.000Z",
  });

  assert.equal(backup.schema, CONFIG_BACKUP_SCHEMA);
  assert.equal(backup.appVersion, "v1.0.120");
  assert.equal(backup.exportedAt, "2026-12-31T08:30:00.000Z");

  // Verify device library entries contain strictly the 5 safe metadata fields.
  assert.deepEqual(Object.keys(backup.preferences.devices.library[idA]).sort(), [
    "alias",
    "favorite",
    "group",
    "hidden",
    "pinned",
  ]);
  assert.deepEqual(backup.preferences.devices.library[idA], {
    alias: "主力工作站",
    group: "办公室",
    favorite: true,
    pinned: true,
    hidden: false,
  });
  assert.deepEqual(backup.preferences.devices.library[idB], {
    alias: "",
    group: "渲染集群",
    favorite: false,
    pinned: false,
    hidden: true,
  });
  assert.equal(backup.summary.snippetCount, 3);
  assert.equal(backup.summary.shortcutCount, 3);
  assert.equal(backup.summary.tunnelTemplateCount, 1);
  assert.equal(backup.summary.deviceMetadataCount, 3);
  assert.equal(
    formatConfigBackupSummary(backup.summary),
    "包含：设备备注/分组 3 项、自定义快捷键、终端命令 3 条、端口转发模板 1 条、画质与外观偏好、音频偏好",
  );

  // Serialize -> parse & validate -> apply into a clean target storage.
  const rawJson = JSON.stringify(backup, null, 2);
  const parsed = parseAndValidateConfigBackup(rawJson);
  assert.equal(parsed.ok, true);
  assert.equal(parsed.error, "");
  assert.deepEqual(parsed.backup.preferences, backup.preferences);

  const targetStorage = createMemoryStorage();
  const applied = applyConfigBackup(parsed.backup, targetStorage, { mode: "merge" });
  assert.ok(applied.appliedKeys.length >= 15);
  assert.equal(applied.needsReloadHint, true);

  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.theme), "dark");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.lang), "en");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.deskWallDensity), "compact");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.hudPinned), "1");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.preset), "qhd");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.preferH265), "1");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.prefer444), "1");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.displayScale), "125");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.voiceInput), "off");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.hostMute), "1");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.crossOSKeymap), "habit");
  assert.equal(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.crossOSWheelInvert), "1");

  // Confirm restored device library parses cleanly via real device-library.js parser.
  const parsedLib = parseDeviceLibrary(targetStorage.getItem(ALLOWLISTED_STORAGE_KEYS.deviceLibrary));
  assert.equal(parsedLib.readOnly, false);
  assert.equal(parsedLib.profiles.length, 2);
  const restoredA = parsedLib.profiles.find((p) => p.id === idA);
  assert.equal(restoredA.group, "办公室");
  assert.equal(restoredA.pin, true);
  assert.equal(restoredA.favorite, true);
  assert.equal(restoredA.hidden, false);

  // Second roundtrip from targetStorage produces identical preferences.
  const reExported = buildConfigBackup(targetStorage, {
    appVersion: "v1.0.120",
    exportedAt: "2026-12-31T08:30:00.000Z",
  });
  assert.deepEqual(reExported.preferences, backup.preferences);
});

test("legacy switchShortcuts.v1 migrates cleanly during export when shortcuts.v2 is absent", () => {
  const storage = createMemoryStorage({
    [ALLOWLISTED_STORAGE_KEYS.legacySwitchShortcuts]: JSON.stringify({
      prev: { code: "ArrowLeft", ctrl: true, alt: true, shift: false, meta: false },
      next: { code: "ArrowRight", ctrl: true, alt: true, shift: false, meta: false },
    }),
  });
  const backup = buildConfigBackup(storage);
  assert.deepEqual(backup.preferences.input.shortcuts, {
    prev: { code: "ArrowLeft", ctrl: true, alt: true, shift: false, meta: false },
    next: { code: "ArrowRight", ctrl: true, alt: true, shift: false, meta: false },
  });
});

test("merge mode preserves existing target data and is idempotent; overwrite replaces collections", () => {
  const idExisting = "1".repeat(64);
  const idImported = "2".repeat(64);
  const target = createMemoryStorage({
    unrelatedSecret: "never-touch-me",
    [ALLOWLISTED_STORAGE_KEYS.deviceAliases]: JSON.stringify({
      [`id:${idExisting}`]: "本机已有备注",
    }),
    [ALLOWLISTED_STORAGE_KEYS.deviceGroups]: JSON.stringify(["本地分组"]),
    [ALLOWLISTED_STORAGE_KEYS.deviceLibrary]: JSON.stringify([
      {
        id: idExisting,
        name: "LOCAL-PC",
        mac: "02:01:02:03:04:05",
        address: "192.168.1.9:48733",
        last: 12345,
        group: "本地分组",
        pin: false,
        favorite: true,
        hidden: false,
      },
    ]),
    [ALLOWLISTED_STORAGE_KEYS.terminalSnippets]: JSON.stringify([
      { id: "local-1", name: "本地命令", command: "ls -la" },
    ]),
  });

  const incoming = {
    schema: CONFIG_BACKUP_SCHEMA,
    preferences: {
      appearance: { theme: "system", lang: "system" },
      devices: {
        groups: ["新分组"],
        aliases: { [`id:${idImported}`]: "新迁移主机" },
        library: {
          [idImported]: { alias: "新迁移主机", group: "新分组", favorite: true, pinned: true, hidden: false },
        },
      },
      terminal: {
        snippets: [{ id: "imp-1", name: "查看GPU", command: "nvidia-smi" }],
      },
    },
  };

  // Merge twice -> preserves existing + adds imported without duplicating snippets.
  applyConfigBackup(incoming, target, { mode: "merge" });
  applyConfigBackup(incoming, target, { mode: "merge" });

  assert.equal(target.getItem("unrelatedSecret"), "never-touch-me");
  assert.equal(target.getItem(ALLOWLISTED_STORAGE_KEYS.theme), null);
  assert.equal(target.getItem(ALLOWLISTED_STORAGE_KEYS.lang), null);
  const mergedAliases = JSON.parse(target.getItem(ALLOWLISTED_STORAGE_KEYS.deviceAliases));
  assert.equal(mergedAliases[`id:${idExisting}`], "本机已有备注");
  assert.equal(mergedAliases[`id:${idImported}`], "新迁移主机");
  const mergedSnippets = JSON.parse(target.getItem(ALLOWLISTED_STORAGE_KEYS.terminalSnippets));
  assert.equal(mergedSnippets.length, 2);

  // Overwrite mode replaces imported collections directly without touching non-allowlisted keys.
  applyConfigBackup(incoming, target, { mode: "overwrite" });
  assert.equal(target.getItem("unrelatedSecret"), "never-touch-me");
  const overwrittenAliases = JSON.parse(target.getItem(ALLOWLISTED_STORAGE_KEYS.deviceAliases));
  assert.deepEqual(overwrittenAliases, { [`id:${idImported}`]: "新迁移主机" });
  const overwrittenSnippets = JSON.parse(target.getItem(ALLOWLISTED_STORAGE_KEYS.terminalSnippets));
  assert.equal(overwrittenSnippets.length, 1);
  assert.equal(overwrittenSnippets[0].name, "查看GPU");
});

test("security negative: secrets in storage never appear in exported JSON", () => {
  const idSafe = "c".repeat(64);
  const poisonedStorage = createMemoryStorage({
    // Arbitrary secret / ephemeral keys that must never even be read:
    token: "top-secret-token-value",
    "linzhuo.authToken": "Bearer super-secret-jwt",
    "linzhuo.invite": "lanremote://192.168.1.50:48733#pairing-secret",
    "linzhuo.hub.secret": "linzhuo-hub://hub-secret-credential",
    "linzhuo.privateKey": "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBg==\n-----END PRIVATE KEY-----",
    "linzhuo.cookie": "session_cookie=abc",
    "linzhuo.password": "hunter2",
    "linzhuo.autoReconnect.v1": JSON.stringify([{ fingerprint: idSafe, expiresAt: Date.now() + 60000 }]),
    "linzhuo.knownDevices.v1": JSON.stringify([{ mac: "02:11:22:33:44:55", address: "10.0.0.5:48733", id: idSafe, name: "SecretLAN" }]),
    "linzhuo.updateReceipts.v1": JSON.stringify([{ id: "r1" }]),
    "linzhuo.h265Fallback.v1": JSON.stringify({ [idSafe]: { reason: "timeout" } }),

    // Safe preference keys poisoned with embedded secrets:
    [ALLOWLISTED_STORAGE_KEYS.theme]: "dark",
    [ALLOWLISTED_STORAGE_KEYS.deviceGroups]: JSON.stringify([
      "正常分组",
      "lanremote://leak",
      "linzhuo-hub://leak",
      "Bearer abc",
      "-----BEGIN RSA",
    ]),
    [ALLOWLISTED_STORAGE_KEYS.deviceAliases]: JSON.stringify({
      [`id:${idSafe}`]: "安全主机",
      token: "leaked-token",
      "invite:abc": "bad",
      "id:deadbeef": "lanremote://192.168.1.1:48733#xyz",
      "id:cafebabe": "linzhuo-hub://secret-hub",
      "id:11223344": "Bearer secret-jwt",
      "id:55667788": "-----BEGIN PRIVATE KEY-----",
    }),
    [ALLOWLISTED_STORAGE_KEYS.deviceLibrary]: JSON.stringify([
      {
        id: idSafe,
        name: "SafeHost",
        group: "正常分组",
        pin: true,
        favorite: true,
        hidden: false,
        invite: "lanremote://secret-invite",
        url: "https://internal.local/secret",
        token: "dev-token",
        secret: "dev-secret",
        auth: "Bearer dev-auth",
        key: "dev-key",
        password: "dev-password",
        fingerprint: "fp-secret-material",
        address: "192.168.1.50:48733",
        mac: "02:11:22:33:44:55",
        paired: true,
        admin: true,
      },
    ]),
    [ALLOWLISTED_STORAGE_KEYS.terminalSnippets]: JSON.stringify([
      { id: "ok-1", name: "查看磁盘", command: "df -h" },
      { id: "secret-token", name: "安全重命名", command: "uptime" },
      { id: "bad-1", name: "带Bearer", command: "curl -H 'Authorization: Bearer abc123' http://localhost" },
      { id: "bad-2", name: "带配对链接", command: "echo lanremote://192.168.1.2:48733#secret" },
      { id: "bad-3", name: "带Hub链接", command: "echo linzhuo-hub://secret" },
      { id: "bad-4", name: "带私钥", command: "cat <<EOF\n-----BEGIN PRIVATE KEY-----\nabc\nEOF" },
    ]),
    [ALLOWLISTED_STORAGE_KEYS.tunnelTemplates]: JSON.stringify([
      {
        label: "Jupyter",
        localPort: 8888,
        remotePort: 8888,
        deviceName: "安全主机",
        token: "tunnel-secret",
        hostKey: "ssh-ed25519 AAAA",
        invite: "lanremote://x",
        auth: "Bearer z",
      },
      { label: "保留端口", localPort: 48733, remotePort: 80, deviceName: "安全主机" },
      { label: "非法远端端口", localPort: 9000, remotePort: 48738, deviceName: "安全主机" },
    ]),
  });

  const backup = buildConfigBackup(poisonedStorage);
  const serialized = JSON.stringify(backup);

  // None of the injected secrets or forbidden patterns may appear anywhere in exported JSON!
  for (const forbidden of [
    "top-secret-token-value",
    "super-secret-jwt",
    "pairing-secret",
    "hub-secret-credential",
    "MIIEvQIBADANBg",
    "session_cookie",
    "hunter2",
    "SecretLAN",
    "lanremote://",
    "linzhuo-hub://",
    "Bearer ",
    "-----BEGIN ",
    "PRIVATE KEY",
    "dev-token",
    "dev-secret",
    "dev-password",
    "fp-secret-material",
    "internal.local",
    "tunnel-secret",
    "ssh-ed25519",
    "192.168.1.50",
    "02:11:22:33:44:55",
  ]) {
    assert.equal(serialized.includes(forbidden), false, `Export leaked forbidden substring: ${forbidden}`);
  }

  // Legitimate safe data survived intact!
  assert.equal(backup.preferences.appearance.theme, "dark");
  assert.deepEqual(backup.preferences.devices.groups, ["正常分组"]);
  assert.deepEqual(backup.preferences.devices.aliases, { [`id:${idSafe}`]: "安全主机" });
  assert.deepEqual(backup.preferences.devices.library[idSafe], {
    alias: "安全主机",
    group: "正常分组",
    favorite: true,
    pinned: true,
    hidden: false,
  });
  assert.equal(backup.preferences.terminal.snippets.length, 2);
  assert.equal(backup.preferences.terminal.snippets[0].command, "df -h");
  assert.equal(backup.preferences.terminal.snippets[1].command, "uptime");
  assert.ok(!/token|secret/i.test(backup.preferences.terminal.snippets[1].id));
  assert.deepEqual(backup.preferences.tunnels.templates, [
    { label: "Jupyter", localPort: 8888, remotePort: 8888, deviceName: "安全主机" },
  ]);
});

test("security negative: imported JSON strips disallowed keys, secrets, and proto pollution", () => {
  const idSafe = "d".repeat(64);
  const rawMalicious = JSON.stringify({
    schema: CONFIG_BACKUP_SCHEMA,
    exportedAt: "2026-12-31T08:00:00Z",
    appVersion: "v1.0.120",
    token: "top-level-token",
    invite: "lanremote://evil",
    preferences: {
      credentials: { password: "secret", auth: "Bearer xyz" },
      appearance: {
        theme: "light",
        lang: "zh-CN",
        secretField: "nope",
        token: "nope",
      },
      devices: {
        aliases: {
          [`id:${idSafe}`]: "设计机",
          token: "evil",
          "id:12345678": "Bearer stolen",
          "id:87654321": "linzhuo-hub://stolen",
          "mac:not-a-mac": "bad",
        },
        library: {
          [idSafe]: {
            alias: "设计机",
            group: "设计",
            favorite: true,
            pinned: false,
            hidden: false,
            invite: "lanremote://stolen",
            url: "https://evil.example",
            token: "stolen",
            secret: "stolen",
            auth: "Bearer x",
            key: "k",
            password: "p",
            fingerprint: "fp",
          },
        },
      },
      terminal: {
        snippets: [
          { id: "ok", name: "状态", command: "git status" },
          { id: "evil1", name: "泄漏", command: "curl -H 'Bearer abc'" },
          { id: "evil2", name: "私钥", command: "-----BEGIN PRIVATE KEY-----" },
          { id: "evil3", name: "配对", command: "lanremote://1.2.3.4:48733#abc" },
        ],
      },
      input: {
        shortcuts: {
          fullscreen: { code: "F11", ctrl: false, alt: false, shift: false, meta: false },
          // Invalid specs must be dropped:
          release: { code: "Escape", ctrl: false, alt: false, shift: false, meta: false },
          mic: { code: "KeyA", ctrl: false, alt: false, shift: false, meta: false },
          sas: { code: "ControlLeft", ctrl: true, alt: false, shift: false, meta: false },
          evilSlot: { code: "F12", ctrl: false, alt: false, shift: false, meta: false },
        },
      },
    },
  });

  // Also inject raw "__proto__" property in JSON text to test prototype pollution defense.
  const withProto = rawMalicious.replace(
    '"preferences":{',
    '"preferences":{"__proto__":{"polluted":true},',
  );

  const res = parseAndValidateConfigBackup(withProto);
  assert.equal(res.ok, true);
  assert.equal(({}).polluted, undefined);

  const exportedAgain = JSON.stringify(res.backup);
  for (const banned of [
    "top-level-token",
    "credentials",
    "secretField",
    "lanremote://",
    "linzhuo-hub://",
    "Bearer ",
    "-----BEGIN ",
    "PRIVATE KEY",
    "evil.example",
    "fingerprint",
    "evilSlot",
  ]) {
    assert.equal(exportedAgain.includes(banned), false, `Sanitized import retained banned content: ${banned}`);
  }

  assert.deepEqual(res.backup.preferences.devices.library[idSafe], {
    alias: "设计机",
    group: "设计",
    favorite: true,
    pinned: false,
    hidden: false,
  });
  assert.deepEqual(res.backup.preferences.terminal.snippets, [
    { id: "ok", name: "状态", command: "git status" },
  ]);
  assert.deepEqual(res.backup.preferences.input.shortcuts, {
    fullscreen: { code: "F11", ctrl: false, alt: false, shift: false, meta: false },
  });

  const target = createMemoryStorage();
  applyConfigBackup(res.backup, target);
  for (const k of target.keys()) {
    assert.ok(Object.values(ALLOWLISTED_STORAGE_KEYS).includes(k), `Unexpected key written to storage: ${k}`);
  }
});

test("assertNoSecretsInExport blocks every forbidden key name, value pattern, and disallowed entry field", () => {
  const forbiddenKeys = [
    { token: "1" },
    { authToken: "1" },
    { secret: "1" },
    { password: "1" },
    { privateKey: "1" },
    { auth: "1" },
    { cookie: "1" },
    { credential: "1" },
    { invite: "1" },
    { certPem: "1" },
    { nested: { deep: [{ my_token: "x" }] } },
  ];
  for (const obj of forbiddenKeys) {
    assert.throws(() => assertNoSecretsInExport(obj), /forbidden secret key/i);
  }

  const forbiddenValues = [
    { note: "lanremote://192.168.1.2:48733#abc" },
    { note: "linzhuo-hub://abc-def" },
    { note: "Authorization: Bearer eyJhbGciOi..." },
    { note: "-----BEGIN RSA PRIVATE KEY-----" },
    { note: "some PRIVATE KEY text" },
  ];
  for (const obj of forbiddenValues) {
    assert.throws(() => assertNoSecretsInExport(obj), /forbidden secret value/i);
  }

  // Disallowed device entry field (e.g., url / fingerprint / key)
  assert.throws(
    () =>
      assertNoSecretsInExport({
        schema: CONFIG_BACKUP_SCHEMA,
        preferences: {
          devices: {
            library: {
              pc1: { alias: "A", group: "", favorite: false, pinned: false, hidden: false, fingerprint: "abc" },
            },
          },
        },
      }),
    /disallowed device entry field/i,
  );

  // Disallowed tunnel template field
  assert.throws(
    () =>
      assertNoSecretsInExport({
        schema: CONFIG_BACKUP_SCHEMA,
        preferences: {
          tunnels: {
            templates: [{ label: "Web", localPort: 3000, remotePort: 3000, deviceName: "PC", hostKey: "abc" }],
          },
        },
      }),
    /disallowed tunnel template field/i,
  );

  // Cyclic object reference protection
  const cyclic = { a: 1 };
  cyclic.self = cyclic;
  assert.throws(() => assertNoSecretsInExport(cyclic), /cyclic/i);

  // Clean payload passes
  const clean = { schema: CONFIG_BACKUP_SCHEMA, preferences: { appearance: { theme: "dark" } } };
  assert.equal(assertNoSecretsInExport(clean), clean);
});

test("parseAndValidateConfigBackup rejects invalid JSON, wrong schema, bad root, and >1 MiB payloads", () => {
  assert.equal(parseAndValidateConfigBackup("").ok, false);
  assert.equal(parseAndValidateConfigBackup("{broken json").ok, false);
  assert.equal(parseAndValidateConfigBackup("[]").ok, false);
  assert.equal(parseAndValidateConfigBackup("null").ok, false);
  assert.equal(parseAndValidateConfigBackup('"string"').ok, false);

  // Wrong schema
  assert.equal(
    parseAndValidateConfigBackup(JSON.stringify({ schema: "linzhuo-config-v99", preferences: {} })).ok,
    false,
  );
  assert.equal(
    parseAndValidateConfigBackup(JSON.stringify({ preferences: {} })).ok,
    false,
  );
  // Missing preferences object
  assert.equal(
    parseAndValidateConfigBackup(JSON.stringify({ schema: CONFIG_BACKUP_SCHEMA, preferences: [] })).ok,
    false,
  );

  // > 1 MiB ASCII payload rejected
  const oversizedAscii = JSON.stringify({
    schema: CONFIG_BACKUP_SCHEMA,
    preferences: { appearance: { theme: "dark" } },
    pad: "x".repeat(MAX_CONFIG_BACKUP_BYTES + 16),
  });
  const asciiRes = parseAndValidateConfigBackup(oversizedAscii);
  assert.equal(asciiRes.ok, false);
  assert.match(asciiRes.error, /1 MB/);

  // > 1 MiB multi-byte UTF-8 payload (char length < 1 MiB, UTF-8 byteLength > 1 MiB) rejected
  const oversizedUtf8 = JSON.stringify({
    schema: CONFIG_BACKUP_SCHEMA,
    preferences: { appearance: { theme: "dark" } },
    pad: "中".repeat(Math.ceil(MAX_CONFIG_BACKUP_BYTES / 3) + 100),
  });
  assert.ok(oversizedUtf8.length < MAX_CONFIG_BACKUP_BYTES);
  const utf8Res = parseAndValidateConfigBackup(oversizedUtf8);
  assert.equal(utf8Res.ok, false);
  assert.match(utf8Res.error, /1 MB/);
});

test("buildConfigBackupFilename formats clean YYYY-MM-DD json filename", () => {
  const name = buildConfigBackupFilename(new Date(2026, 11, 31));
  assert.equal(name, "linzhuo-config-2026-12-31.json");
});

test("mountConfigBackup wires export, preview confirmation, cancel, and live apply", () => {
  const storage = createMemoryStorage({
    [ALLOWLISTED_STORAGE_KEYS.theme]: "dark",
    [ALLOWLISTED_STORAGE_KEYS.terminalSnippets]: JSON.stringify([
      { id: "s1", name: "磁盘", command: "df -h" },
    ]),
  });

  const elements = new Map([
    ["#config-backup-section", createMockElement("section")],
    ["#config-export-btn", createMockElement("button")],
    ["#config-import-btn", createMockElement("button")],
    ["#config-import-input", createMockElement("input")],
    ["#config-import-confirm", createMockElement("div", { hidden: true })],
    ["#config-import-meta", createMockElement("p")],
    ["#config-import-summary", createMockElement("p")],
    ["#config-import-apply-btn", createMockElement("button")],
    ["#config-import-cancel-btn", createMockElement("button")],
    ["#config-backup-msg", createMockElement("p", { hidden: true })],
    ["#software-version", createMockElement("span", { textContent: "v1.0.120" })],
  ]);
  const mockDoc = {
    querySelector(selector) {
      return elements.get(selector) || null;
    },
  };

  const downloads = [];
  const appliedEvents = [];
  const ctrl = mountConfigBackup(mockDoc, storage, {
    downloadFile(filename, jsonText, backup) {
      downloads.push({ filename, jsonText, backup });
    },
    onApplied(result, backup) {
      appliedEvents.push({ result, backup });
    },
  });
  assert.ok(ctrl);

  // 1. Click export
  elements.get("#config-export-btn").click();
  assert.equal(downloads.length, 1);
  assert.match(downloads[0].filename, /^linzhuo-config-\d{4}-\d{2}-\d{2}\.json$/);
  assert.equal(downloads[0].backup.appVersion, "v1.0.120");
  assert.equal(elements.get("#config-backup-msg").hidden, false);
  assert.equal(elements.get("#config-backup-msg").dataset.error, "false");

  // 2. Import invalid file -> shows error, keeps confirm box hidden
  const badRes = ctrl.handleFileText("{not-json", "bad.json");
  assert.equal(badRes.ok, false);
  assert.equal(elements.get("#config-import-confirm").hidden, true);
  assert.equal(elements.get("#config-backup-msg").dataset.error, "true");

  // 3. Import valid file -> shows preview box, then cancel leaves storage untouched
  const incomingJson = JSON.stringify({
    schema: CONFIG_BACKUP_SCHEMA,
    appVersion: "v1.0.119",
    preferences: {
      appearance: { theme: "light", lang: "en" },
      devices: { aliases: { "mac:02:11:22:33:44:55": "办公室 Mac" } },
      input: {
        shortcuts: {
          fullscreen: { code: "F10", ctrl: false, alt: false, shift: false, meta: false },
        },
      },
      terminal: {
        snippets: [{ id: "s2", name: "日志", command: "journalctl -n 50" }],
      },
    },
  });

  const okRes = ctrl.handleFileText(incomingJson, "my-backup.json");
  assert.equal(okRes.ok, true);
  assert.equal(elements.get("#config-import-confirm").hidden, false);
  assert.equal(elements.get("#config-import-meta").textContent, "my-backup.json · v1.0.119");
  assert.match(elements.get("#config-import-summary").textContent, /设备备注\/分组 1 项/);
  assert.match(elements.get("#config-import-summary").textContent, /自定义快捷键/);
  assert.match(elements.get("#config-import-summary").textContent, /终端命令 1 条/);

  elements.get("#config-import-cancel-btn").click();
  assert.equal(elements.get("#config-import-confirm").hidden, true);
  assert.equal(storage.getItem(ALLOWLISTED_STORAGE_KEYS.theme), "dark");
  assert.equal(appliedEvents.length, 0);

  // 4. Re-load and confirm apply -> updates storage and fires onApplied
  ctrl.handleFileText(incomingJson, "my-backup.json");
  elements.get("#config-import-apply-btn").click();
  assert.equal(elements.get("#config-import-confirm").hidden, true);
  assert.equal(appliedEvents.length, 1);
  assert.equal(storage.getItem(ALLOWLISTED_STORAGE_KEYS.theme), "light");
  assert.equal(storage.getItem(ALLOWLISTED_STORAGE_KEYS.lang), "en");
  assert.equal(elements.get("#config-backup-msg").dataset.error, "false");
  assert.match(elements.get("#config-backup-msg").textContent, /配置已导入并生效/);
});

test("index.html and ui-interactions.js wire config backup section inside about settings pane", () => {
  const html = readFileSync(join(here, "web", "index.html"), "utf8");
  const aboutStart = html.indexOf('data-settings-pane="about"');
  const toolModalStart = html.indexOf('id="tool-modal-backdrop"');
  assert.ok(aboutStart > 0 && toolModalStart > aboutStart, "Could not locate about settings pane");
  const aboutPane = html.slice(aboutStart, toolModalStart);

  for (const requiredId of [
    'id="config-backup-section"',
    'id="config-backup-title"',
    'id="config-export-btn"',
    'id="config-import-btn"',
    'id="config-import-input"',
    'type="file"',
    'accept=".json,application/json"',
    'id="config-import-confirm"',
    'id="config-import-meta"',
    'id="config-import-summary"',
    'id="config-import-apply-btn"',
    'id="config-import-cancel-btn"',
    'id="config-backup-msg"',
  ]) {
    assert.ok(aboutPane.includes(requiredId), `Missing ${requiredId} inside about settings pane`);
  }

  assert.ok(aboutPane.includes("配置备份与迁移"));
  assert.ok(aboutPane.includes("导出配置 (.json)"));
  assert.ok(aboutPane.includes("导入配置…"));
  assert.ok(aboutPane.includes("确认导入并生效"));

  const uiJs = readFileSync(join(here, "web", "ui-interactions.js"), "utf8");
  assert.match(uiJs, /import\s*\{[^}]*mountConfigBackup[^}]*\}\s*from\s*"\.\/config-backup\.js"/);
  assert.match(uiJs, /mountConfigBackup\s*\(/);
});
