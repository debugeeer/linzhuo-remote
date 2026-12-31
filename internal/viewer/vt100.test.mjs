import assert from "node:assert/strict";
import test from "node:test";

import {
  VT100Terminal,
  applySgrParams,
  buildRowRuns,
  charDisplayWidth,
  isWideChar,
  styleToCss,
} from "./web/vt100.js";

test("primary and alternate screen buffer (?1049h/l, ?47h/l, ?1047h/l) preserve primary content and cursor", () => {
  const term = new VT100Terminal({ cols: 40, rows: 6, maxScrollback: 50 });
  term.write("user@host:~$ ls\r\n");
  term.write("file1.txt  file2.txt\r\n");
  term.write("user@host:~$ vim");
  const savedRow = term.cursorRow;
  const savedCol = term.cursorCol;
  assert.equal(savedRow, 2);
  assert.equal(savedCol, 16);

  // Enter alternate screen (vim/htop/less)
  term.write("\x1b[?1049h");
  assert.equal(term.isAltScreen, true);
  assert.equal(term.cursorRow, 0);
  assert.equal(term.cursorCol, 0);
  assert.equal(term.getLineText(0), "");

  // Draw full-screen TUI
  term.write("\x1b[1;1H-- VIM BUFFER --");
  term.write("\x1b[6;1H-- INSERT --");
  assert.equal(term.getLineText(0), "-- VIM BUFFER --");
  assert.equal(term.getLineText(5), "-- INSERT --");

  // Exit alternate screen: primary grid and cursor must be intact
  term.write("\x1b[?1049l");
  assert.equal(term.isAltScreen, false);
  assert.equal(term.cursorRow, savedRow);
  assert.equal(term.cursorCol, savedCol);
  assert.equal(term.getLineText(0), "user@host:~$ ls");
  assert.equal(term.getLineText(1), "file1.txt  file2.txt");
  assert.equal(term.getLineText(2), "user@host:~$ vim");

  // Legacy ?47h / ?47l and ?1047h / ?1047l
  term.write("\x1b[?1047h\x1b[1;1HALT1047\x1b[?1047l");
  assert.equal(term.isAltScreen, false);
  assert.equal(term.getLineText(0), "user@host:~$ ls");

  term.write("\x1b[?47h\x1b[1;1HALT47\x1b[?47l");
  assert.equal(term.isAltScreen, false);
  assert.equal(term.getLineText(0), "user@host:~$ ls");
});

test("cursor save/restore (ESC 7/8 and CSI s/u) restores position and SGR attributes", () => {
  const term = new VT100Terminal({ cols: 30, rows: 5 });
  term.write("\x1b[2;5H\x1b[1;32m");
  term.write("\x1b7"); // DECSC
  term.write("\x1b[4;10H\x1b[0;31mRED");
  term.write("\x1b8"); // DECRC
  assert.equal(term.cursorRow, 1);
  assert.equal(term.cursorCol, 4);
  assert.equal(term.style.bold, true);
  assert.equal(term.style.fg, "#3fb950");

  term.write("OK");
  assert.equal(term.getLineText(1), "    OK");

  // CSI s / CSI u
  term.write("\x1b[1;3H\x1b[s\x1b[5;20HX\x1b[uZ");
  assert.equal(term.getLineText(0), "  Z");
  assert.equal(term.getLineText(4), "                   X");
});

test("cursor addressing (CUP/HVP, CUU/D/F/B, CNL, CPL, CHA, VPA) works accurately", () => {
  const term = new VT100Terminal({ cols: 20, rows: 8 });
  term.write("\x1b[3;4HA"); // (2,3) -> 'A', cursor at (2,4)
  term.write("\x1b[2AB");   // up 2 -> (0,4) -> 'B', cursor at (0,5)
  term.write("\x1b[3BC");   // down 3 -> (3,5) -> 'C', cursor at (3,6)
  term.write("\x1b[2CD");   // right 2 -> (3,8) -> 'D', cursor at (3,9)
  term.write("\x1b[5DE");   // left 5 -> (3,4) -> 'E', cursor at (3,5)
  term.write("\x1b[2EF");   // next line 2 -> (5,0) -> 'F'
  term.write("\x1b[1FG");   // prev line 1 -> (4,0) -> 'G'
  term.write("\x1b[10GH");  // CHA col 10 -> (4,9) -> 'H'
  term.write("\x1b[7dI");   // VPA row 7 -> (6,10) -> 'I'
  term.write("\x1b[2;2fJ"); // HVP -> (1,1) -> 'J'

  assert.equal(term.getLineText(0), "    B");
  assert.equal(term.getLineText(1), " J");
  assert.equal(term.getLineText(2), "   A");
  assert.equal(term.getLineText(3), "    EC  D");
  assert.equal(term.getLineText(4), "G        H");
  assert.equal(term.getLineText(5), "F");
  assert.equal(term.getLineText(6), "          I");
});

test("erase commands (ED J 0/1/2/3, EL K 0/1/2, ECH X) clear exact cell ranges", () => {
  const term = new VT100Terminal({ cols: 10, rows: 4, maxScrollback: 10 });
  term.write("0123456789\r\nABCDEFGHIJ\r\nabcdefghij\r\n9876543210");

  // EL 0: erase from cursor to end of line
  term.write("\x1b[2;4H\x1b[K");
  assert.equal(term.getLineText(1), "ABC");

  // EL 1: erase from start of line through cursor
  term.write("\x1b[3;4H\x1b[1K");
  assert.equal(term.getLineText(2), "    efghij");

  // EL 2: erase entire line
  term.write("\x1b[4;5H\x1b[2K");
  assert.equal(term.getLineText(3), "");

  // ECH: erase 3 chars at cursor without moving cursor
  term.write("\x1b[1;3H\x1b[3X");
  assert.equal(term.getLineText(0), "01   56789");
  assert.equal(term.cursorRow, 0);
  assert.equal(term.cursorCol, 2);

  // ED 0: erase from cursor to end of screen
  term.write("\x1b[2;2H\x1b[0J");
  assert.equal(term.getLineText(0), "01   56789");
  assert.equal(term.getLineText(1), "A");
  assert.equal(term.getLineText(2), "");

  // ED 1: erase from start of screen to cursor
  term.write("\x1b[1;5H\x1b[1J");
  assert.equal(term.getLineText(0), "     56789");

  // Push lines into scrollback then ED 3 clears scrollback, ED 2 clears screen
  term.write("\x1b[4;1H\r\nL1\r\nL2\r\nL3");
  assert.ok(term.scrollback.length >= 2);
  term.write("\x1b[3J");
  assert.equal(term.scrollback.length, 0);
  term.write("\x1b[2J");
  assert.deepEqual(term.getScreenLines(), ["", "", "", ""]);
});

test("scroll regions (DECSTBM), SU/SD, IL/DL, ICH/DCH, IND/RI/NEL preserve header and footer", () => {
  const term = new VT100Terminal({ cols: 16, rows: 5 });
  term.write("\x1b[1;1HHEADER");
  term.write("\x1b[2;1HL1");
  term.write("\x1b[3;1HL2");
  term.write("\x1b[4;1HL3");
  term.write("\x1b[5;1HFOOTER");

  // Restrict scrolling to rows 2..4 (1-indexed)
  term.write("\x1b[2;4r");
  assert.equal(term.cursorRow, 0);
  assert.equal(term.cursorCol, 0);

  // Move to bottom of scroll region (row 4) and emit IND (ESC D)
  term.write("\x1b[4;1H\x1bDL4");
  assert.deepEqual(term.getScreenLines(), ["HEADER", "L2", "L3", "L4", "FOOTER"]);

  // Move to top of scroll region (row 2) and emit RI (ESC M)
  term.write("\x1b[2;1H\x1bML0");
  assert.deepEqual(term.getScreenLines(), ["HEADER", "L0", "L2", "L3", "FOOTER"]);

  // SU / SD inside scroll region
  term.write("\x1b[1S");
  assert.deepEqual(term.getScreenLines(), ["HEADER", "L2", "L3", "", "FOOTER"]);
  term.write("\x1b[1T");
  assert.deepEqual(term.getScreenLines(), ["HEADER", "", "L2", "L3", "FOOTER"]);

  // IL / DL at row 3
  term.write("\x1b[3;1H\x1b[1LNEW");
  assert.deepEqual(term.getScreenLines(), ["HEADER", "", "NEW", "L2", "FOOTER"]);
  term.write("\x1b[3;1H\x1b[1M");
  assert.deepEqual(term.getScreenLines(), ["HEADER", "", "L2", "", "FOOTER"]);

  // ICH / DCH on row 1
  term.write("\x1b[1;3H\x1b[2@XY");
  assert.equal(term.getLineText(0), "HEXYADER");
  term.write("\x1b[1;3H\x1b[2P");
  assert.equal(term.getLineText(0), "HEADER");

  // NEL (ESC E)
  term.write("\x1b[2;5H\x1bENEL!");
  assert.equal(term.getLineText(2), "NEL!");
});

test("carriage return progress bar overwrite works in-place without adding extra lines", () => {
  const term = new VT100Terminal({ cols: 40, rows: 4 });
  term.write("Downloading:  10% [==        ]");
  term.write("\rDownloading:  50% [=====     ]");
  term.write("\rDownloading: 100% [==========]\x1b[K");
  assert.equal(term.getLineText(0), "Downloading: 100% [==========]");
  assert.equal(term.getLineText(1), "");
  assert.equal(term.cursorRow, 0);
});

test("SGR handles all attributes, resets, 16 colors, 256-color, 24-bit RGB, and colon sub-params", () => {
  const term = new VT100Terminal({ cols: 40, rows: 3 });
  term.write(
    "\x1b[1;2;3;4;7;8;9;31;44mALL" +
    "\x1b[22;23;24;27;28;29;39;49mPLAIN" +
    "\x1b[38;5;208;48;5;17mC256" +
    "\x1b[38;2;12;34;56;48;2;200;150;100mRGB" +
    "\x1b[38:2::9;8:7m" +
    "\x1b[0m",
  );

  const row = term.grid[0];
  // 'A' at col 0 has all attributes
  assert.equal(row[0].ch, "A");
  assert.equal(row[0].bold, true);
  assert.equal(row[0].dim, true);
  assert.equal(row[0].italic, true);
  assert.equal(row[0].underline, true);
  assert.equal(row[0].inverse, true);
  assert.equal(row[0].hidden, true);
  assert.equal(row[0].strikethrough, true);
  assert.equal(row[0].fg, "#f85149");
  assert.equal(row[0].bg, "#58a6ff");

  // 'P' at col 3 has all reset
  assert.equal(row[3].ch, "P");
  assert.equal(row[3].bold, false);
  assert.equal(row[3].dim, false);
  assert.equal(row[3].italic, false);
  assert.equal(row[3].underline, false);
  assert.equal(row[3].inverse, false);
  assert.equal(row[3].hidden, false);
  assert.equal(row[3].strikethrough, false);
  assert.equal(row[3].fg, "");
  assert.equal(row[3].bg, "");

  // 'C' at col 8 has 256-color fg/bg
  assert.equal(row[8].ch, "C");
  assert.equal(row[8].fg, "rgb(255,135,0)");
  assert.equal(row[8].bg, "rgb(0,0,95)");

  // 'R' at col 12 has 24-bit RGB fg/bg
  assert.equal(row[12].ch, "R");
  assert.equal(row[12].fg, "rgb(12,34,56)");
  assert.equal(row[12].bg, "rgb(200,150,100)");

  // Colon syntax helper check
  const colonStyled = applySgrParams(undefined, "38:2::10:20:30;48:5:232;4:3");
  assert.equal(colonStyled.fg, "rgb(10,20,30)");
  assert.equal(colonStyled.bg, "rgb(8,8,8)");
  assert.equal(colonStyled.underline, true);
  const css = styleToCss({ underline: true, strikethrough: true, hidden: true, bg: "#111" });
  assert.ok(css.includes("color:transparent"));
  assert.ok(css.includes("background-color:#111"));
  assert.ok(css.includes("text-decoration:underline line-through"));
});

test("CJK wide characters maintain 2-column alignment, wrap cleanly, and repair overwrites", () => {
  assert.equal(isWideChar("中"), true);
  assert.equal(isWideChar("A"), false);
  assert.equal(charDisplayWidth("文".codePointAt(0)), 2);
  assert.equal(charDisplayWidth("a".codePointAt(0)), 1);

  const term = new VT100Terminal({ cols: 8, rows: 3 });
  term.write("中文AB");
  assert.equal(term.cursorCol, 6);
  assert.equal(term.grid[0][0].ch, "中");
  assert.equal(term.grid[0][0].width, 2);
  assert.equal(term.grid[0][1].ch, "");
  assert.equal(term.grid[0][1].width, 0);
  assert.equal(term.grid[0][2].ch, "文");
  assert.equal(term.grid[0][4].ch, "A");
  assert.equal(term.grid[0][5].ch, "B");
  assert.equal(term.getLineText(0), "中文AB");

  // One column left (col 7): writing a wide char should wrap to next line cleanly
  term.write("X"); // col 6 -> 7
  term.write("测"); // cannot fit at col 7 -> wraps to row 1 col 0..1
  assert.equal(term.getLineText(0), "中文ABX");
  assert.equal(term.getLineText(1), "测");
  assert.equal(term.cursorRow, 1);
  assert.equal(term.cursorCol, 2);

  // Overwriting the right half of '中' (col 1) must clear left half cleanly
  term.write("\x1b[1;2H!");
  assert.equal(term.grid[0][0].ch, " ");
  assert.equal(term.grid[0][0].width, 1);
  assert.equal(term.grid[0][1].ch, "!");
  assert.equal(term.getLineText(0), " !文ABX");
});

test("private modes (?1h/l, ?25h/l, ?2004h/l), OSC titles, DCS/APC ignore, DSR, and split chunks", () => {
  const titles = [];
  const replies = [];
  let bells = 0;

  const term = new VT100Terminal({
    cols: 30,
    rows: 5,
    onTitleChange: (t) => titles.push(t),
    onResponse: (r) => replies.push(r),
    onBell: () => { bells++; },
  });

  // Multi-mode DECSET split across chunks (?1h + ?2004h) plus cursor hide (?25l)
  term.write("\x1b[?1;200");
  term.write("4h\x1b[?25l");
  assert.equal(term.applicationCursorKeys, true);
  assert.equal(term.bracketedPaste, true);
  assert.equal(term.cursorVisible, false);

  term.write("\x1b[?25h\x1b[?1l\x1b[?2004l");
  assert.equal(term.applicationCursorKeys, false);
  assert.equal(term.bracketedPaste, false);
  assert.equal(term.cursorVisible, true);

  // OSC title (BEL and ST), BEL, DCS, APC, PM must not leak text into buffer
  term.write("\x1b]0;htop — node01\x07");
  term.write("\x1b]2;vim README.md\x1b\\");
  term.write("\x1bP+q544e\x1b\\");
  term.write("\x1b_Gignored-kitty-apc\x1b\\");
  term.write("\x1b^ignored-pm\x1b\\");
  term.write("\x07Hello\tWorld");

  assert.deepEqual(titles, ["htop — node01", "vim README.md"]);
  assert.equal(bells, 1);
  assert.equal(term.getLineText(0), "Hello   World"); // tab stop at col 8

  // DSR cursor position query
  term.write("\x1b[3;7H\x1b[6n");
  assert.deepEqual(replies, ["\x1b[3;7R"]);

  // DEC line drawing charset (ESC ( 0 ... ESC ( B)
  term.write("\x1b[2;1H\x1b(0lqqqk\x1b(B");
  assert.equal(term.getLineText(1), "┌───┐");
});

test("scrollback ring buffer respects maxScrollback and resize preserves visible content", () => {
  const term = new VT100Terminal({ cols: 20, rows: 4, maxScrollback: 5 });
  for (let i = 1; i <= 12; i++) {
    term.write(`line-${i}${i < 12 ? "\r\n" : ""}`);
  }
  assert.equal(term.scrollback.length, 5);
  assert.deepEqual(term.getScrollbackLines(), ["line-4", "line-5", "line-6", "line-7", "line-8"]);
  assert.deepEqual(term.getScreenLines(), ["line-9", "line-10", "line-11", "line-12"]);

  // Shrink height from 4 to 2 while cursor is at row 3: top 2 visible rows move to scrollback
  term.resize(10, 2);
  assert.equal(term.cols, 10);
  assert.equal(term.rows, 2);
  assert.equal(term.cursorRow, 1);
  assert.deepEqual(term.getScreenLines(), ["line-11", "line-12"]);
  assert.deepEqual(term.getScrollbackLines().slice(-2), ["line-9", "line-10"]);

  // Expand back to 4 rows
  term.resize(25, 4);
  assert.equal(term.cols, 25);
  assert.equal(term.rows, 4);
  assert.equal(term.getLineText(0), "line-11");
  assert.equal(term.getLineText(1), "line-12");
});

test("renderHtml strictly escapes HTML, groups identical styles, and shows/hides cursor", () => {
  const term = new VT100Terminal({ cols: 30, rows: 2 });
  term.write("\x1b[1;31m<script>x</script>\x1b[0m");
  const html = term.renderHtml({ focused: true });

  assert.ok(!html.includes("<script>"), "raw HTML must never appear unescaped");
  assert.ok(html.includes("&lt;script&gt;x&lt;/script&gt;"));
  assert.ok(html.includes("vt-cursor-focused"));

  // Check run grouping: the 18-char styled string should be 1 run (plus 1 cursor cell)
  const runs = buildRowRuns(term.grid[0], term.cursorCol);
  assert.equal(runs.length, 2);
  assert.equal(runs[0].text, "<script>x</script>");
  assert.equal(runs[1].isCursor, true);

  // Hiding cursor via ?25l omits cursor span
  term.write("\x1b[?25l");
  const hiddenHtml = term.renderHtml({ focused: true });
  assert.ok(!hiddenHtml.includes("vt-cursor"));
});

test("renderToDom uses CSP-safe CSSOM properties without inline style attributes and handles alt screen", () => {
  // Minimal mock DOM verifying zero setAttribute("style", ...) calls
  function createMockDoc() {
    class MockNode {
      constructor(tag) {
        this.tagName = tag;
        this.className = "";
        this.textContent = "";
        this.hidden = false;
        this.childNodes = [];
        this.style = {};
        this.attributes = {};
        this.ownerDocument = doc;
      }
      setAttribute(k, v) {
        if (k === "style") throw new Error("CSP violation: setAttribute('style') forbidden");
        this.attributes[k] = String(v);
      }
      append(...nodes) {
        for (const n of nodes) {
          if (n && n._isFragment) {
            for (const c of n.childNodes) {
              c.parentNode = this;
              this.childNodes.push(c);
            }
            n.childNodes = [];
          } else {
            n.parentNode = this;
            this.childNodes.push(n);
          }
        }
      }
      replaceChildren(...nodes) {
        this.childNodes = [];
        this.append(...nodes);
      }
      replaceChild(newChild, oldChild) {
        const idx = this.childNodes.indexOf(oldChild);
        if (idx !== -1) {
          newChild.parentNode = this;
          this.childNodes[idx] = newChild;
        }
      }
      get firstChild() {
        return this.childNodes[0] || null;
      }
      get lastChild() {
        return this.childNodes[this.childNodes.length - 1] || null;
      }
      remove() {
        if (!this.parentNode) return;
        const idx = this.parentNode.childNodes.indexOf(this);
        if (idx !== -1) this.parentNode.childNodes.splice(idx, 1);
      }
    }
    const doc = {
      createElement: (tag) => new MockNode(tag),
      createTextNode: (text) => {
        const n = new MockNode("#text");
        n.textContent = String(text);
        return n;
      },
      createDocumentFragment: () => {
        const f = new MockNode("#fragment");
        f._isFragment = true;
        return f;
      },
    };
    return doc;
  }

  const doc = createMockDoc();
  const container = doc.createElement("div");
  const term = new VT100Terminal({ cols: 20, rows: 3, maxScrollback: 20 });

  term.write("sb1\r\nsb2\r\n\x1b[1;32mhi\x1b[0m\r\nrow2\r\nrow3");
  term.renderToDom(container, { focused: true });

  const [sbWrap, screenWrap] = container.childNodes;
  assert.equal(sbWrap.hidden, false);
  assert.equal(sbWrap.childNodes.length, 2);
  assert.equal(screenWrap.childNodes.length, 3);
  const styledSpan = screenWrap.childNodes[0].childNodes[0];
  assert.equal(styledSpan.style.color, "#3fb950");
  assert.ok(styledSpan.className.includes("vt-bold"));

  // Enter alt screen: scrollback hidden cleanly
  term.write("\x1b[?1049h\x1b[1;1HTUI");
  term.renderToDom(container, { focused: true });
  assert.equal(sbWrap.hidden, true);
  assert.equal(sbWrap.childNodes.length, 0);

  // Leave alt screen: scrollback restored cleanly
  term.write("\x1b[?1049l");
  term.renderToDom(container, { focused: true });
  assert.equal(sbWrap.hidden, false);
  assert.equal(sbWrap.childNodes.length, 2);
});
