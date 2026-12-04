/* Mahjong Soul Interactive Table & Visual Tile-Picker WWYD Analyzer
 * Strictly compliant with Persona's controlled QuickJS Web Runtime:
 * - Pure DOM construction via createElement/textContent
 * - 100% offline deterministic solver parity with mahjong_engine.go
 */
(function () {
  "use strict";

  const Solver = globalThis.MahjongSolver;
  const Sprites = globalThis.MahjongTileSprites;

  const I18N = {
    zh: {
      brandTitle: "雀魂牌效台",
      brandSub: "离线立直麻将 · 1:1 沉浸牌桌",
      tabTrainer: "牌效练习",
      tabWWYD: "何切分析",
      red5: "赤五",
      nextHand: "下一手",
      random14: "随机14张",
      roundPrefix: ["東一局", "東二局", "東三局", "東四局", "南一局", "南二局", "南三局", "南四局"],
      seatWinds: ["東", "南", "西", "北"],
      wallLeft: "余牌",
      doraInd: "宝牌指示",
      doraActual: "宝牌",
      shantenWin: "和了 AGARI",
      shantenTenpai: "听牌 TENPAI",
      shantenN: function (n) { return n + "向听"; },
      statStreak: "连对",
      statAccuracy: "命中率",
      statHands: "已练",
      statHandCount: "手牌",
      statVisibleCount: "可见牌",
      statOptimalCount: "最优解",
      riverPromptTrainer: "牌河 · 点击下方任意手牌直接切出",
      riverChosenTitle: "已切出",
      riverVisibleTitle: "可见牌 / 牌河（点击牌面移除）",
      riverVisibleEmpty: "可见牌 / 牌河 · 切换下方目标即可点牌加入",
      trayPromptPre: "悬停抬牌 · 点击手牌直接切出（支持 ←/→ 与 Enter）",
      trayHoverPre: function (name) { return "当前悬停：" + name + " — 点击切出"; },
      trayOptimal: "★ 最优切牌",
      traySuboptimal: function (delta, shDelta) {
        if (shDelta > 0) {
          return "退向听 (+" + shDelta + "向听)";
        }
        return "可优化 (少 " + delta + " 枚进张)";
      },
      trayCutPrefix: "切 ",
      trayUkeireSummary: function (cnt, kinds) { return cnt + " 枚 · " + kinds + " 种"; },
      trayNoImproving: "无有效进张",
      tray13Label: "13张听/进张预览",
      trayWinLabel: "已和了！点击任意牌查看退回听牌或重选",
      trayNeedMore: function (n) { return "再从下方选牌盘添加 " + n + " 张手牌即可实时分析"; },
      crownOptimal: "最优",
      markCut: "已切",
      kbdSelect: "选牌",
      kbdDiscard: "切出",
      kbdNext: "下一手",
      recentStreak: "近期战绩",
      comparisonTitle: "何切候选对比",
      comparisonSub: "点击任意候选行可在牌桌上联动预览对应有效进张",
      retryHand: "重做本手",
      openInWWYD: "转到何切深度分析",
      rankOptimal: "★ 最优",
      rankPicked: "你的选择",
      sameShantenTitle: "维持向听候选",
      backtrackToggle: function (n, open) { return (open ? "收起" : "展开") + "退向听候选 (" + n + " 种)"; },
      pickerTitle: "看图选牌盘",
      pickerSub: "点击立体牌面加入牌桌（手牌满14张时将替换摸牌），点击手牌或牌河即可移除",
      targetHand: function (n) { return "手牌 (" + n + "/14)"; },
      targetVisible: function (n) { return "可见牌 / 牌河 (" + n + ")"; },
      undo: "撤销",
      clear: "清空",
      presets: "经典牌例",
      suitNames: ["万子", "筒子", "索子", "字牌"],
      mpszHandLabel: "手牌 MPSZ",
      mpszVisibleLabel: "可见牌 MPSZ",
      mpszApply: "同步",
      wwydResultTitle14: "何切图形化分析结果",
      wwydResultTitle13: "13张有效进张分析",
      wwydResultSub14: "悬停手牌或点击下方候选行，实时查看立体进张牌面与余张",
      wwydResultSub13: "再点选 1 张牌作为摸牌，即可查看全部 14 张切牌排行",
      waitingPrompt: function (have) { return "当前手牌 " + have + " 张，请继续点击上方选牌盘补足至 13 或 14 张。"; },
      handEmptyHint: "点击下方 37 种立体牌面组建手牌",
      kindsUnit: "种",
      tilesUnit: "枚",
      presetList: [
        { id: "classic", label: "经典一向听", hand: "456m24p45s1122233z", visible: "3p" },
        { id: "pinfu", label: "平和两面", hand: "23406m3467p45678s", visible: "5m2s" },
        { id: "chiitoi", label: "七对子听牌", hand: "1122m3344p5566s17z", visible: "7z" },
        { id: "kokushi", label: "国士十三面", hand: "129m19p19s1234567z", visible: "" },
        { id: "chinitsu", label: "赤五清一色", hand: "11234067889m234p", visible: "1m4m7m" },
      ],
    },
    en: {
      brandTitle: "Mahjong Soul Table",
      brandSub: "Offline Riichi · 1:1 Interactive Table",
      tabTrainer: "Efficiency Trainer",
      tabWWYD: "WWYD Analyzer",
      red5: "Red 5",
      nextHand: "Next Hand",
      random14: "Random 14",
      roundPrefix: ["East 1", "East 2", "East 3", "East 4", "South 1", "South 2", "South 3", "South 4"],
      seatWinds: ["E", "S", "W", "N"],
      wallLeft: "Left",
      doraInd: "Dora Ind.",
      doraActual: "Dora",
      shantenWin: "AGARI",
      shantenTenpai: "TENPAI",
      shantenN: function (n) { return n + "-Shanten"; },
      statStreak: "Streak",
      statAccuracy: "Hit Rate",
      statHands: "Hands",
      statHandCount: "Hand",
      statVisibleCount: "Visible",
      statOptimalCount: "Optimal",
      riverPromptTrainer: "Discard River · Click any tile in your hand to discard",
      riverChosenTitle: "Discarded",
      riverVisibleTitle: "Visible / River / Dora (click a tile to remove)",
      riverVisibleEmpty: "Visible / River · Switch target below to add visible tiles",
      trayPromptPre: "Hover to lift · Click any tile directly on the table to discard (←/→ + Enter)",
      trayHoverPre: function (name) { return "Hovering: " + name + " — Click to discard"; },
      trayOptimal: "★ Optimal Discard!",
      traySuboptimal: function (delta, shDelta) {
        if (shDelta > 0) {
          return "Backtracks (+" + shDelta + " shanten)";
        }
        return "Suboptimal (-" + delta + " ukeire)";
      },
      trayCutPrefix: "Cut ",
      trayUkeireSummary: function (cnt, kinds) { return cnt + " tiles · " + kinds + " kinds"; },
      trayNoImproving: "No improving draws",
      tray13Label: "13-Tile Improving Draws",
      trayWinLabel: "Winning hand (Agari)! Click a tile to adjust or compare.",
      trayNeedMore: function (n) { return "Pick " + n + " more tile(s) from the visual palette below to analyze"; },
      crownOptimal: "BEST",
      markCut: "CUT",
      kbdSelect: "Select",
      kbdDiscard: "Discard",
      kbdNext: "Next",
      recentStreak: "Recent",
      comparisonTitle: "Ranked Discard Comparison",
      comparisonSub: "Click any candidate row to preview its improving tiles on the table",
      retryHand: "Retry Hand",
      openInWWYD: "Inspect in WWYD",
      rankOptimal: "★ Best",
      rankPicked: "Your Cut",
      sameShantenTitle: "Same-Shanten Candidates",
      backtrackToggle: function (n, open) { return (open ? "Hide " : "Show ") + "Backtracking Candidates (" + n + ")"; },
      pickerTitle: "Visual 37-Tile Picker",
      pickerSub: "Click any tile sprite to add (replaces the 14th tsumo tile when full); click hand or river tiles to remove",
      targetHand: function (n) { return "Hand (" + n + "/14)"; },
      targetVisible: function (n) { return "Visible / River (" + n + ")"; },
      undo: "Undo",
      clear: "Clear",
      presets: "Classic Presets",
      suitNames: ["Man", "Pin", "Sou", "Honor"],
      mpszHandLabel: "Hand MPSZ",
      mpszVisibleLabel: "Visible MPSZ",
      mpszApply: "Sync",
      wwydResultTitle14: "Graphical WWYD Analysis",
      wwydResultTitle13: "13-Tile Ukeire Analysis",
      wwydResultSub14: "Hover any tile in hand or click a row below to preview visual improving draws",
      wwydResultSub13: "Pick 1 more tile as your tsumo draw for full 14-tile discard rankings",
      waitingPrompt: function (have) { return have + " tiles in hand — pick up to 13 or 14 tiles from the palette above."; },
      handEmptyHint: "Click tiles in the 37-tile visual palette below to build a hand",
      kindsUnit: "kinds",
      tilesUnit: "tiles",
      presetList: [
        { id: "classic", label: "Classic 1-Shanten", hand: "456m24p45s1122233z", visible: "3p" },
        { id: "pinfu", label: "Pinfu Ryanmen", hand: "23406m3467p45678s", visible: "5m2s" },
        { id: "chiitoi", label: "Chiitoitsu Tenpai", hand: "1122m3344p5566s17z", visible: "7z" },
        { id: "kokushi", label: "13-Way Kokushi", hand: "129m19p19s1234567z", visible: "" },
        { id: "chinitsu", label: "Red-5 Chinitsu", hand: "11234067889m234p", visible: "1m4m7m" },
      ],
    },
  };

  const TILE_NAMES_ZH = {
    "0m": "赤五万", "1m": "一万", "2m": "二万", "3m": "三万", "4m": "四万", "5m": "五万", "6m": "六万", "7m": "七万", "8m": "八万", "9m": "九万",
    "0p": "赤五筒", "1p": "一筒", "2p": "二筒", "3p": "三筒", "4p": "四筒", "5p": "五筒", "6p": "六筒", "7p": "七筒", "8p": "八筒", "9p": "九筒",
    "0s": "赤五索", "1s": "一索", "2s": "二索", "3s": "三索", "4s": "四索", "5s": "五索", "6s": "六索", "7s": "七索", "8s": "八索", "9s": "九索",
    "1z": "東", "2z": "南", "3z": "西", "4z": "北", "5z": "白", "6z": "發", "7z": "中",
  };

  const TILE_NAMES_EN = {
    "0m": "Red 5m", "1m": "1m", "2m": "2m", "3m": "3m", "4m": "4m", "5m": "5m", "6m": "6m", "7m": "7m", "8m": "8m", "9m": "9m",
    "0p": "Red 5p", "1p": "1p", "2p": "2p", "3p": "3p", "4p": "4p", "5p": "5p", "6p": "6p", "7p": "7p", "8p": "8p", "9p": "9p",
    "0s": "Red 5s", "1s": "1s", "2s": "2s", "3s": "3s", "4s": "4s", "5s": "5s", "6s": "6s", "7s": "7s", "8s": "8s", "9s": "9s",
    "1z": "East", "2z": "South", "3z": "West", "4z": "North", "5z": "White", "6z": "Green", "7z": "Red",
  };

  const PALETTE_ROWS = [
    ["1m", "2m", "3m", "4m", "5m", "0m", "6m", "7m", "8m", "9m"],
    ["1p", "2p", "3p", "4p", "5p", "0p", "6p", "7p", "8p", "9p"],
    ["1s", "2s", "3s", "4s", "5s", "0s", "6s", "7s", "8s", "9s"],
    ["1z", "2z", "3z", "4z", "5z", "6z", "7z"],
  ];

  // ==================== Pure DOM Helpers ====================
  function el(tag, attrs, children) {
    const node = document.createElement(tag);
    if (attrs) {
      for (const k in attrs) {
        if (!Object.prototype.hasOwnProperty.call(attrs, k)) continue;
        const val = attrs[k];
        if (val === undefined || val === null || val === false) continue;
        if (k === "className") {
          node.className = val;
        } else if (k === "text") {
          node.textContent = String(val);
        } else if (k === "style" && typeof val === "object") {
          for (const sk in val) {
            if (Object.prototype.hasOwnProperty.call(val, sk)) {
              node.style[sk] = val[sk];
            }
          }
        } else if (k.indexOf("on") === 0 && typeof val === "function") {
          node.addEventListener(k.slice(2).toLowerCase(), val);
        } else if (val === true) {
          node.setAttribute(k, "");
        } else {
          node.setAttribute(k, String(val));
        }
      }
    }
    if (children !== undefined && children !== null) {
      const list = Array.isArray(children) ? children : [children];
      for (let i = 0; i < list.length; i++) {
        const ch = list[i];
        if (ch === undefined || ch === null || ch === false) continue;
        if (typeof ch === "string" || typeof ch === "number") {
          node.appendChild(document.createTextNode(String(ch)));
        } else {
          node.appendChild(ch);
        }
      }
    }
    return node;
  }

  function clearNode(node) {
    while (node.firstChild) {
      node.removeChild(node.firstChild);
    }
  }

  function tileName(tok, lang) {
    return (lang === "en" ? TILE_NAMES_EN : TILE_NAMES_ZH)[tok] || tok;
  }

  function spriteImg(tok, className, altText) {
    return el("img", {
      src: Sprites[tok] || Sprites.back,
      alt: altText || tok,
      className: className,
      draggable: "false",
    });
  }

  // ==================== Application State ====================
  const state = {
    lang: "zh",
    mode: "trainer", // "trainer" | "wwyd"
    redFives: true,
    seed: 2026,
    handIndex: 0,
    roundIdx: 0,

    // Trainer state
    drill: null,
    chosenIdx: null, // index in drill.tokens when discarded
    trainerHoveredIdx: null,
    trainerPreviewTile: null, // tile index (0..33) locked from ranking row
    trainerShowBacktrack: false,
    streak: 0,
    totalPlayed: 0,
    totalHits: 0,
    history: [], // array of booleans

    // WWYD state
    wwydHand: [], // array of tokens up to 14
    wwydVisible: [], // array of visible tokens
    wwydTarget: "hand", // "hand" | "visible"
    wwydUndo: [], // stack of { hand, visible }
    wwydHoverTile: null, // tile index (0..33)
    wwydLockedTile: null, // tile index (0..33)
    wwydShowBacktrack: false,
    wwydError: "",
    wwydPresetId: "classic",
  };

  function t() {
    return I18N[state.lang];
  }

  function countUsage(handTokens, visibleTokens) {
    const counts = new Uint8Array(34);
    const reds = { "0m": 0, "0p": 0, "0s": 0 };
    const all = handTokens.concat(visibleTokens);
    for (let i = 0; i < all.length; i++) {
      const tok = all[i];
      counts[Solver.codeToTile(tok)]++;
      if (Solver.isRedToken(tok)) {
        reds[tok]++;
      }
    }
    return { counts: counts, reds: reds };
  }

  function remainingForPalette(tok, usage) {
    const tile = Solver.codeToTile(tok);
    const baseRem = 4 - usage.counts[tile];
    if (Solver.isRedToken(tok)) {
      return Math.min(baseRem, Math.max(0, 1 - usage.reds[tok]));
    }
    return Math.max(0, baseRem);
  }

  function dealTrainerHand(seed) {
    state.seed = seed;
    state.drill = Solver.generateDrill(seed, state.redFives);
    state.chosenIdx = null;
    state.trainerHoveredIdx = null;
    state.trainerPreviewTile = null;
    state.trainerShowBacktrack = false;
  }

  function loadWWYDPreset(presetId) {
    const list = I18N.zh.presetList;
    let found = list[0];
    for (let i = 0; i < list.length; i++) {
      if (list[i].id === presetId) {
        found = list[i];
        break;
      }
    }
    pushWWYDUndo();
    state.wwydHand = Solver.parseTiles(found.hand).tokens;
    state.wwydVisible = Solver.parseTiles(found.visible || "").tokens;
    state.wwydHoverTile = null;
    state.wwydLockedTile = null;
    state.wwydShowBacktrack = false;
    state.wwydError = "";
    state.wwydPresetId = found.id;
  }

  function pushWWYDUndo() {
    state.wwydUndo.push({
      hand: state.wwydHand.slice(),
      visible: state.wwydVisible.slice(),
    });
    if (state.wwydUndo.length > 40) {
      state.wwydUndo.shift();
    }
  }

  function computeWWYDAnalysis() {
    if (state.wwydHand.length !== 13 && state.wwydHand.length !== 14) {
      return null;
    }
    try {
      const handStr = state.wwydHand.join("");
      const visStr = state.wwydVisible.join("");
      return Solver.analyzeHandFlexible(handStr, visStr);
    } catch (err) {
      state.wwydError = err.message;
      return null;
    }
  }

  function shantenClass(sh) {
    if (sh < 0) return "shanten-win";
    if (sh === 0) return "shanten-0";
    if (sh === 1) return "shanten-1";
    if (sh === 2) return "shanten-2";
    return "shanten-deep";
  }

  function shantenText(sh) {
    const tr = t();
    if (sh < 0) return tr.shantenWin;
    if (sh === 0) return tr.shantenTenpai;
    return tr.shantenN(sh);
  }

  function countBadgeClass(n) {
    if (n >= 4) return "count-4";
    if (n === 3) return "count-3";
    if (n === 2) return "count-2";
    return "count-1";
  }

  function renderUkeireMiniStrip(ukeireTiles) {
    const strip = el("div", { className: "ukeire-tile-strip" });
    if (!ukeireTiles || ukeireTiles.length === 0) {
      strip.appendChild(el("span", { className: "no-ukeire-note", text: t().trayNoImproving }));
      return strip;
    }
    for (let i = 0; i < ukeireTiles.length; i++) {
      const u = ukeireTiles[i];
      const card = el("div", {
        className: "ukeire-mini-card",
        title: tileName(u.code, state.lang) + " ×" + u.remaining,
      }, [
        spriteImg(u.code, "ukeire-mini-img", tileName(u.code, state.lang)),
        el("span", { className: "count-pill " + countBadgeClass(u.remaining), text: "×" + u.remaining }),
      ]);
      strip.appendChild(card);
    }
    return strip;
  }

  function findDiscardOption(analysis, tileIdx) {
    if (!analysis || !analysis.discards) return null;
    for (let i = 0; i < analysis.discards.length; i++) {
      if (analysis.discards[i].discard === tileIdx) {
        return analysis.discards[i];
      }
    }
    return null;
  }

  function optimalTileSet(analysis) {
    const set = new Set();
    if (!analysis || !analysis.discards) return set;
    for (let i = 0; i < analysis.discards.length; i++) {
      if (analysis.discards[i].best) {
        set.add(analysis.discards[i].discard);
      }
    }
    return set;
  }

  // ==================== Render Functions ====================
  function renderTopHUD() {
    const tr = t();
    document.documentElement.lang = state.lang === "zh" ? "zh-CN" : "en";
    document.getElementById("brand-title").textContent = tr.brandTitle;
    document.getElementById("brand-sub").textContent = tr.brandSub;

    const tabTrainer = document.getElementById("tab-trainer");
    const tabWWYD = document.getElementById("tab-wwyd");
    tabTrainer.textContent = tr.tabTrainer;
    tabWWYD.textContent = tr.tabWWYD;
    tabTrainer.classList.toggle("is-active", state.mode === "trainer");
    tabWWYD.classList.toggle("is-active", state.mode === "wwyd");
    tabTrainer.setAttribute("aria-selected", String(state.mode === "trainer"));
    tabWWYD.setAttribute("aria-selected", String(state.mode === "wwyd"));

    const btnRed5 = document.getElementById("btn-red5");
    document.getElementById("label-red5").textContent = tr.red5;
    btnRed5.classList.toggle("is-on", state.redFives);
    btnRed5.setAttribute("aria-pressed", String(state.redFives));

    document.getElementById("btn-next").textContent = state.mode === "trainer" ? tr.nextHand : tr.random14;
    document.getElementById("btn-lang-zh").classList.toggle("is-active", state.lang === "zh");
    document.getElementById("btn-lang-en").classList.toggle("is-active", state.lang === "en");
  }

  function renderOppWall() {
    const wall = document.getElementById("opp-wall");
    if (wall.childNodes.length === 13) return;
    clearNode(wall);
    for (let i = 0; i < 13; i++) {
      wall.appendChild(spriteImg("back", "opp-wall-tile", ""));
    }
  }

  function renderCenterPlaque(wwydAnalysis) {
    const tr = t();
    const isTrainer = state.mode === "trainer";
    document.getElementById("seat-wind").textContent = tr.seatWinds[state.roundIdx % 4];
    document.getElementById("round-label").textContent = tr.roundPrefix[state.roundIdx % tr.roundPrefix.length];
    document.getElementById("wall-left-label").textContent = tr.wallLeft;

    let wallLeft = 70;
    let shanten = null;
    let doraInd = "5m";

    if (isTrainer && state.drill) {
      wallLeft = state.chosenIdx !== null ? 69 : 70;
      shanten = state.drill.analysis.shanten;
      doraInd = state.drill.doraIndicator;
    } else {
      wallLeft = Math.max(0, 122 - state.wwydHand.length - state.wwydVisible.length);
      if (wwydAnalysis) {
        shanten = wwydAnalysis.shanten;
      }
      doraInd = state.wwydVisible.length > 0 ? state.wwydVisible[0] : "5p";
    }
    document.getElementById("wall-left-num").textContent = String(wallLeft);

    const shBadge = document.getElementById("shanten-badge");
    if (shanten === null) {
      shBadge.className = "shanten-pill shanten-deep";
      shBadge.textContent = state.wwydHand.length + "/14";
    } else {
      shBadge.className = "shanten-pill " + shantenClass(shanten);
      shBadge.textContent = shantenText(shanten);
    }

    document.getElementById("dora-title").textContent = tr.doraInd;
    const doraActual = document.getElementById("dora-actual");
    clearNode(doraActual);
    const actualDoraTok = Solver.doraFromIndicator(doraInd);
    doraActual.appendChild(document.createTextNode(tr.doraActual + ": "));
    doraActual.appendChild(spriteImg(actualDoraTok, "dora-mini-img", tileName(actualDoraTok, state.lang)));
    doraActual.appendChild(document.createTextNode(tileName(actualDoraTok, state.lang)));

    const deadWall = document.getElementById("dead-wall");
    clearNode(deadWall);
    for (let i = 0; i < 5; i++) {
      if (i === 2) {
        deadWall.appendChild(spriteImg(doraInd, "dead-wall-tile is-dora-ind", tileName(doraInd, state.lang)));
      } else {
        deadWall.appendChild(spriteImg("back", "dead-wall-tile", ""));
      }
    }

    const stats = document.getElementById("plaque-stats");
    clearNode(stats);
    if (isTrainer) {
      const rate = state.totalPlayed > 0 ? Math.round((state.totalHits / state.totalPlayed) * 100) + "%" : "—";
      stats.appendChild(el("span", { className: "stat-item" }, [
        tr.statStreak + " ",
        el("span", { className: "stat-val accent-gold", text: String(state.streak) }),
      ]));
      stats.appendChild(el("span", { className: "stat-item" }, [
        tr.statAccuracy + " ",
        el("span", { className: "stat-val accent-emerald", text: rate }),
      ]));
      stats.appendChild(el("span", { className: "stat-item" }, [
        tr.statHands + " ",
        el("span", { className: "stat-val", text: String(state.totalPlayed) }),
      ]));
    } else {
      const optCount = wwydAnalysis && wwydAnalysis.mode === 14 ? optimalTileSet(wwydAnalysis).size : 0;
      stats.appendChild(el("span", { className: "stat-item" }, [
        tr.statHandCount + " ",
        el("span", { className: "stat-val accent-gold", text: state.wwydHand.length + "/14" }),
      ]));
      stats.appendChild(el("span", { className: "stat-item" }, [
        tr.statVisibleCount + " ",
        el("span", { className: "stat-val", text: String(state.wwydVisible.length) }),
      ]));
      stats.appendChild(el("span", { className: "stat-item" }, [
        tr.statOptimalCount + " ",
        el("span", { className: "stat-val accent-emerald", text: optCount > 0 ? optCount + " " + tr.kindsUnit : "—" }),
      ]));
    }
  }

  function renderRiver() {
    const tr = t();
    const river = document.getElementById("river-zone");
    clearNode(river);

    if (state.mode === "trainer") {
      if (state.chosenIdx === null || !state.drill) {
        river.classList.remove("has-tiles");
        river.appendChild(el("span", { className: "river-header-note", text: tr.riverPromptTrainer }));
        return;
      }
      river.classList.add("has-tiles");
      const chosenTok = state.drill.tokens[state.chosenIdx];
      const chosenOpt = findDiscardOption(state.drill.analysis, Solver.codeToTile(chosenTok));
      const isBest = chosenOpt && chosenOpt.best;
      river.appendChild(el("span", { className: "river-header-note", text: tr.riverChosenTitle }));
      const wrap = el("div", {
        className: "river-tile-wrap " + (isBest ? "is-chosen-best" : "is-chosen"),
      }, [
        spriteImg(chosenTok, "river-tile-img", tileName(chosenTok, state.lang)),
        el("span", { className: "river-tag", text: tileName(chosenTok, state.lang) }),
      ]);
      river.appendChild(wrap);
      return;
    }

    // WWYD mode: display visible/river tiles, clickable to remove
    if (state.wwydVisible.length === 0) {
      river.classList.remove("has-tiles");
      river.appendChild(el("span", { className: "river-header-note", text: tr.riverVisibleEmpty }));
      return;
    }
    river.classList.add("has-tiles");
    river.appendChild(el("span", { className: "river-header-note", text: tr.riverVisibleTitle }));
    const grid = el("div", { className: "river-grid" });
    for (let i = 0; i < state.wwydVisible.length; i++) {
      const idx = i;
      const tok = state.wwydVisible[idx];
      const btn = el("button", {
        type: "button",
        className: "river-tile-btn",
        title: tileName(tok, state.lang),
        "aria-label": tileName(tok, state.lang),
        onClick: function () {
          pushWWYDUndo();
          state.wwydVisible.splice(idx, 1);
          state.wwydError = "";
          renderAll();
        },
      }, [
        spriteImg(tok, "river-tile-img", tileName(tok, state.lang)),
        el("span", { className: "river-remove-hint", text: "×", "aria-hidden": "true" }),
      ]);
      grid.appendChild(btn);
    }
    river.appendChild(grid);
  }

  function renderUkeireTray(wwydAnalysis) {
    const tr = t();
    const tray = document.getElementById("ukeire-tray");
    clearNode(tray);

    if (state.mode === "trainer" && state.drill) {
      if (state.chosenIdx === null) {
        tray.classList.add("is-idle");
        const hoverTok = state.trainerHoveredIdx !== null ? state.drill.tokens[state.trainerHoveredIdx] : null;
        const msg = hoverTok ? tr.trayHoverPre(tileName(hoverTok, state.lang)) : tr.trayPromptPre;
        const row = el("div", { className: "tray-hint-row" });
        if (hoverTok) {
          row.appendChild(spriteImg(hoverTok, "tray-cut-img", tileName(hoverTok, state.lang)));
        }
        row.appendChild(el("span", { text: msg }));
        tray.appendChild(row);
        return;
      }

      tray.classList.remove("is-idle");
      const analysis = state.drill.analysis;
      const bestOpt = analysis.discards[0];
      const chosenTok = state.drill.tokens[state.chosenIdx];
      const chosenTile = Solver.codeToTile(chosenTok);
      const chosenOpt = findDiscardOption(analysis, chosenTile);

      // Show either currently hovered tile, locked candidate row, or user's chosen discard.
      let previewTile = chosenTile;
      let previewTok = chosenTok;
      if (state.trainerHoveredIdx !== null) {
        previewTok = state.drill.tokens[state.trainerHoveredIdx];
        previewTile = Solver.codeToTile(previewTok);
      } else if (state.trainerPreviewTile !== null) {
        previewTile = state.trainerPreviewTile;
        previewTok = Solver.tileToCode(previewTile);
      }
      const previewOpt = findDiscardOption(analysis, previewTile) || chosenOpt;

      const summary = el("div", { className: "tray-summary" });
      if (chosenOpt && chosenOpt.best) {
        summary.appendChild(el("span", { className: "verdict-pill verdict-optimal", text: tr.trayOptimal }));
      } else if (chosenOpt) {
        const shDelta = chosenOpt.shanten - bestOpt.shanten;
        const ukDelta = bestOpt.ukeire_count - chosenOpt.ukeire_count;
        summary.appendChild(el("span", {
          className: "verdict-pill verdict-suboptimal",
          text: tr.traySuboptimal(ukDelta, shDelta),
        }));
      }

      summary.appendChild(el("div", { className: "tray-cut-badge" }, [
        spriteImg(previewTok, "tray-cut-img", tileName(previewTok, state.lang)),
        el("div", { className: "tray-cut-meta" }, [
          el("span", { className: "tray-cut-title", text: tr.trayCutPrefix + tileName(previewTok, state.lang) + " → " + shantenText(previewOpt.shanten) }),
          el("span", { className: "tray-cut-sub", text: tr.trayUkeireSummary(previewOpt.ukeire_count, previewOpt.ukeire_tiles.length) }),
        ]),
      ]));

      tray.appendChild(summary);
      tray.appendChild(renderUkeireMiniStrip(previewOpt.ukeire_tiles));
      return;
    }

    // WWYD mode
    if (!wwydAnalysis) {
      tray.classList.add("is-idle");
      const need = Math.max(0, 13 - state.wwydHand.length);
      tray.appendChild(el("div", { className: "tray-hint-row", text: tr.trayNeedMore(need) }));
      return;
    }

    tray.classList.remove("is-idle");
    if (wwydAnalysis.mode === 13) {
      tray.appendChild(el("div", { className: "tray-summary" }, [
        el("span", { className: "shanten-pill " + shantenClass(wwydAnalysis.shanten), text: shantenText(wwydAnalysis.shanten) }),
        el("div", { className: "tray-cut-meta" }, [
          el("span", { className: "tray-cut-title", text: tr.tray13Label }),
          el("span", { className: "tray-cut-sub", text: tr.trayUkeireSummary(wwydAnalysis.ukeire_count, wwydAnalysis.ukeire_tiles.length) }),
        ]),
      ]));
      tray.appendChild(renderUkeireMiniStrip(wwydAnalysis.ukeire_tiles));
      return;
    }

    // 14-tile WWYD preview
    let activeTile = wwydAnalysis.discards[0].discard;
    if (state.wwydHoverTile !== null) {
      activeTile = state.wwydHoverTile;
    } else if (state.wwydLockedTile !== null) {
      activeTile = state.wwydLockedTile;
    }
    const opt = findDiscardOption(wwydAnalysis, activeTile) || wwydAnalysis.discards[0];
    const tok = findTokenInHand(state.wwydHand, opt.discard) || opt.discard_code;

    const summary = el("div", { className: "tray-summary" });
    if (wwydAnalysis.shanten < 0) {
      summary.appendChild(el("span", { className: "verdict-pill verdict-optimal", text: tr.shantenWin }));
    } else if (opt.best) {
      summary.appendChild(el("span", { className: "verdict-pill verdict-optimal", text: tr.rankOptimal }));
    }
    summary.appendChild(el("div", { className: "tray-cut-badge" }, [
      spriteImg(tok, "tray-cut-img", tileName(tok, state.lang)),
      el("div", { className: "tray-cut-meta" }, [
        el("span", { className: "tray-cut-title", text: tr.trayCutPrefix + tileName(tok, state.lang) + " → " + shantenText(opt.shanten) }),
        el("span", { className: "tray-cut-sub", text: tr.trayUkeireSummary(opt.ukeire_count, opt.ukeire_tiles.length) }),
      ]),
    ]));
    tray.appendChild(summary);
    tray.appendChild(renderUkeireMiniStrip(opt.ukeire_tiles));
  }

  function findTokenInHand(tokens, tileIdx) {
    for (let i = 0; i < tokens.length; i++) {
      if (Solver.codeToTile(tokens[i]) === tileIdx) {
        return tokens[i];
      }
    }
    return null;
  }

  function renderHandRow(wwydAnalysis) {
    const tr = t();
    const row = document.getElementById("hand-row");
    clearNode(row);

    const isTrainer = state.mode === "trainer";
    const tokens = isTrainer ? (state.drill ? state.drill.tokens : []) : state.wwydHand;

    if (tokens.length === 0) {
      row.appendChild(el("div", { className: "hand-empty-slot", text: tr.handEmptyHint }));
      return;
    }

    const analysis = isTrainer ? (state.drill ? state.drill.analysis : null) : (wwydAnalysis && wwydAnalysis.mode === 14 ? wwydAnalysis : null);
    const showOptimal = isTrainer ? state.chosenIdx !== null : (analysis !== null && analysis.shanten >= 0);
    const optSet = showOptimal ? optimalTileSet(analysis) : new Set();

    for (let i = 0; i < tokens.length; i++) {
      const idx = i;
      const tok = tokens[idx];
      const tileIdx = Solver.codeToTile(tok);
      const classes = ["hand-tile"];
      if (tokens.length === 14 && idx === 13) {
        classes.push("is-tsumo");
      }
      if (showOptimal && optSet.has(tileIdx)) {
        classes.push("is-optimal");
      }
      if (isTrainer && state.chosenIdx === idx) {
        classes.push("is-discarded");
      }
      if (isTrainer && state.trainerHoveredIdx === idx) {
        classes.push("is-hovered");
      }
      if (!isTrainer) {
        classes.push("is-removable");
        if (state.wwydHoverTile === tileIdx || (state.wwydHoverTile === null && state.wwydLockedTile === tileIdx)) {
          classes.push("is-hovered");
        }
      }

      const children = [spriteImg(tok, "hand-tile-img", tileName(tok, state.lang))];
      if (showOptimal && optSet.has(tileIdx)) {
        children.push(el("span", { className: "tile-crown", text: "★ " + tr.crownOptimal, "aria-hidden": "true" }));
      }
      if (isTrainer && state.chosenIdx === idx) {
        children.push(el("span", { className: "tile-cut-mark", text: tr.markCut, "aria-hidden": "true" }));
      }
      if (!isTrainer) {
        children.push(el("span", { className: "tile-remove-dot", text: "×", "aria-hidden": "true" }));
      }

      const btn = el("button", {
        type: "button",
        role: "listitem",
        className: classes.join(" "),
        "data-idx": String(idx),
        "data-tile": tok,
        "aria-label": tileName(tok, state.lang),
        onMouseenter: function () {
          if (isTrainer) {
            if (state.trainerHoveredIdx !== idx) {
              state.trainerHoveredIdx = idx;
              renderUkeireTray(null);
            }
          } else {
            if (state.wwydHoverTile !== tileIdx) {
              state.wwydHoverTile = tileIdx;
              renderUkeireTray(wwydAnalysis);
            }
          }
        },
        onMouseleave: function () {
          if (isTrainer) {
            if (state.trainerHoveredIdx === idx) {
              state.trainerHoveredIdx = null;
              renderUkeireTray(null);
            }
          } else {
            if (state.wwydHoverTile === tileIdx) {
              state.wwydHoverTile = null;
              renderUkeireTray(wwydAnalysis);
            }
          }
        },
        onFocus: function () {
          if (isTrainer) {
            state.trainerHoveredIdx = idx;
            renderUkeireTray(null);
          } else {
            state.wwydHoverTile = tileIdx;
            renderUkeireTray(wwydAnalysis);
          }
        },
        onClick: function () {
          if (isTrainer) {
            if (state.chosenIdx === null) {
              commitTrainerDiscard(idx);
            } else {
              state.trainerPreviewTile = tileIdx;
              renderAll();
            }
          } else {
            pushWWYDUndo();
            state.wwydHand.splice(idx, 1);
            state.wwydHoverTile = null;
            state.wwydLockedTile = null;
            state.wwydError = "";
            renderAll();
          }
        },
      }, children);

      row.appendChild(btn);
    }
  }

  function commitTrainerDiscard(idx) {
    if (!state.drill || state.chosenIdx !== null) return;
    state.chosenIdx = idx;
    const tok = state.drill.tokens[idx];
    const opt = findDiscardOption(state.drill.analysis, Solver.codeToTile(tok));
    const isHit = Boolean(opt && opt.best);
    state.totalPlayed++;
    if (isHit) {
      state.totalHits++;
      state.streak++;
    } else {
      state.streak = 0;
    }
    state.history.push(isHit);
    if (state.history.length > 16) {
      state.history.shift();
    }
    renderAll();
  }

  function renderRankingBlock(analysis, options) {
    const tr = t();
    const discards = analysis.discards || [];
    if (discards.length === 0) {
      return el("div", { className: "no-ukeire-note", text: tr.trayNoImproving });
    }

    const bestShanten = discards[0].shanten;
    const maxUkeire = Math.max(1, discards[0].ukeire_count);
    const sameShanten = [];
    const backtrack = [];
    for (let i = 0; i < discards.length; i++) {
      if (discards[i].shanten <= bestShanten) {
        sameShanten.push({ item: discards[i], rank: i + 1 });
      } else {
        backtrack.push({ item: discards[i], rank: i + 1 });
      }
    }

    function buildRow(entry, isBacktrack) {
      const d = entry.item;
      const tok = findTokenInHand(options.handTokens, d.discard) || d.discard_code;
      const isPicked = options.pickedTile !== null && options.pickedTile === d.discard;
      const isFocused = options.focusedTile !== null && options.focusedTile === d.discard;
      const classes = ["candidate-row"];
      if (d.best) classes.push("is-best");
      if (isPicked) classes.push("is-selected");
      if (isFocused) classes.push("is-focused");
      if (isBacktrack) classes.push("is-backtrack");

      const badges = [];
      if (d.best) {
        badges.push(el("span", { className: "rank-badge rank-best", text: tr.rankOptimal }));
      } else {
        badges.push(el("span", { className: "rank-badge rank-normal", text: "#" + entry.rank }));
      }
      if (isPicked) {
        badges.push(el("span", { className: "rank-badge rank-picked", text: tr.rankPicked }));
      }

      const pct = Math.min(100, Math.round((d.ukeire_count / maxUkeire) * 100));
      return el("button", {
        type: "button",
        className: classes.join(" "),
        onClick: function () {
          options.onSelectTile(d.discard);
        },
      }, [
        el("div", { className: "cand-rank-col" }, badges),
        spriteImg(tok, "cand-tile-img", tileName(tok, state.lang)),
        el("div", { className: "cand-meter-col" }, [
          el("div", { className: "cand-meter-top" }, [
            el("span", { className: "shanten-pill " + shantenClass(d.shanten), text: shantenText(d.shanten) }),
            el("span", {
              className: "cand-ukeire-num",
              text: d.ukeire_count + " " + tr.tilesUnit + " (" + d.ukeire_tiles.length + (state.lang === "en" ? " " : "") + tr.kindsUnit + ")",
            }),
          ]),
          el("div", { className: "ukeire-bar-track" }, [
            el("div", { className: "ukeire-bar-fill", style: { width: pct + "%" } }),
          ]),
        ]),
        el("div", { className: "cand-tiles-col" }, [renderUkeireMiniStrip(d.ukeire_tiles)]),
      ]);
    }

    const wrap = el("div");
    const sameList = el("div", { className: "ranking-list" });
    for (let i = 0; i < sameShanten.length; i++) {
      sameList.appendChild(buildRow(sameShanten[i], false));
    }
    wrap.appendChild(sameList);

    if (backtrack.length > 0) {
      const group = el("div", { className: "backtrack-group" });
      const toggleBtn = el("button", {
        type: "button",
        className: "backtrack-toggle",
        text: tr.backtrackToggle(backtrack.length, options.showBacktrack),
        onClick: options.onToggleBacktrack,
      });
      group.appendChild(toggleBtn);
      if (options.showBacktrack) {
        const bList = el("div", { className: "backtrack-list" });
        for (let j = 0; j < backtrack.length; j++) {
          bList.appendChild(buildRow(backtrack[j], true));
        }
        group.appendChild(bList);
      }
      wrap.appendChild(group);
    }
    return wrap;
  }

  function renderTrainerPanel() {
    const tr = t();
    const panel = document.getElementById("trainer-panel");
    clearNode(panel);

    if (state.chosenIdx === null || !state.drill) {
      const card = el("div", { className: "jade-card" }, [
        el("div", { className: "trainer-pre-strip" }, [
          el("div", { className: "kbd-hints" }, [
            el("span", { className: "kbd-item" }, [el("span", { className: "kbd", text: "← / →" }), tr.kbdSelect]),
            el("span", { className: "kbd-item" }, [el("span", { className: "kbd", text: "Enter" }), tr.kbdDiscard]),
            el("span", { className: "kbd-item" }, [el("span", { className: "kbd", text: "N" }), tr.kbdNext]),
          ]),
          el("div", { className: "history-dots" }, [
            el("span", { className: "card-sub", text: tr.recentStreak + ":" }),
          ].concat(
            state.history.length === 0
              ? [el("span", { className: "card-sub", text: "—" })]
              : state.history.map(function (hit) {
                  return el("span", { className: "history-dot " + (hit ? "is-hit" : "is-miss") });
                })
          )),
        ]),
      ]);
      panel.appendChild(card);
      return;
    }

    const chosenTile = Solver.codeToTile(state.drill.tokens[state.chosenIdx]);
    const card = el("div", { className: "jade-card" }, [
      el("div", { className: "card-header" }, [
        el("div", null, [
          el("h2", { className: "card-title", text: tr.comparisonTitle }),
          el("div", { className: "card-sub", text: tr.comparisonSub }),
        ]),
        el("div", { className: "btn-row" }, [
          el("button", {
            type: "button",
            className: "btn-secondary",
            text: tr.retryHand,
            onClick: function () {
              state.chosenIdx = null;
              state.trainerPreviewTile = null;
              renderAll();
            },
          }),
          el("button", {
            type: "button",
            className: "btn-secondary",
            text: tr.openInWWYD,
            onClick: function () {
              pushWWYDUndo();
              state.wwydHand = state.drill.tokens.slice();
              state.wwydVisible = state.drill.visibleTokens.slice();
              state.wwydHoverTile = null;
              state.wwydLockedTile = null;
              state.wwydPresetId = "";
              state.mode = "wwyd";
              renderAll();
            },
          }),
          el("button", {
            type: "button",
            className: "hud-btn-primary",
            text: tr.nextHand,
            onClick: nextHandAction,
          }),
        ]),
      ]),
      renderRankingBlock(state.drill.analysis, {
        handTokens: state.drill.tokens,
        pickedTile: chosenTile,
        focusedTile: state.trainerPreviewTile,
        showBacktrack: state.trainerShowBacktrack,
        onSelectTile: function (tileIdx) {
          state.trainerPreviewTile = tileIdx;
          renderAll();
        },
        onToggleBacktrack: function () {
          state.trainerShowBacktrack = !state.trainerShowBacktrack;
          renderAll();
        },
      }),
    ]);
    panel.appendChild(card);
  }

  function renderWWYDPanel(wwydAnalysis) {
    const tr = t();
    const panel = document.getElementById("wwyd-panel");
    clearNode(panel);

    const usage = countUsage(state.wwydHand, state.wwydVisible);

    // 1. Visual 37-Tile Palette Card
    const pickerCard = el("div", { className: "jade-card" });

    pickerCard.appendChild(el("div", { className: "card-header" }, [
      el("div", null, [
        el("h2", { className: "card-title", text: tr.pickerTitle }),
        el("div", { className: "card-sub", text: tr.pickerSub }),
      ]),
      el("div", { className: "btn-row" }, [
        el("button", {
          type: "button",
          className: "btn-secondary",
          text: tr.undo,
          disabled: state.wwydUndo.length === 0,
          onClick: function () {
            const prev = state.wwydUndo.pop();
            if (!prev) return;
            state.wwydHand = prev.hand;
            state.wwydVisible = prev.visible;
            state.wwydHoverTile = null;
            state.wwydLockedTile = null;
            state.wwydError = "";
            renderAll();
          },
        }),
        el("button", {
          type: "button",
          className: "btn-secondary",
          text: tr.clear,
          onClick: function () {
            pushWWYDUndo();
            if (state.wwydTarget === "hand") {
              state.wwydHand = [];
            } else {
              state.wwydVisible = [];
            }
            state.wwydHoverTile = null;
            state.wwydLockedTile = null;
            state.wwydPresetId = "";
            state.wwydError = "";
            renderAll();
          },
        }),
      ]),
    ]));

    // Target selector + classic presets
    pickerCard.appendChild(el("div", { className: "picker-toolbar" }, [
      el("div", { className: "target-switch", role: "group" }, [
        el("button", {
          type: "button",
          className: "target-btn" + (state.wwydTarget === "hand" ? " is-active" : ""),
          text: tr.targetHand(state.wwydHand.length),
          onClick: function () {
            state.wwydTarget = "hand";
            renderAll();
          },
        }),
        el("button", {
          type: "button",
          className: "target-btn" + (state.wwydTarget === "visible" ? " is-active" : ""),
          text: tr.targetVisible(state.wwydVisible.length),
          onClick: function () {
            state.wwydTarget = "visible";
            renderAll();
          },
        }),
      ]),
      el("div", { className: "preset-row", style: { marginBottom: "0" } }, [
        el("span", { className: "preset-label", text: tr.presets + ":" }),
      ].concat(
        tr.presetList.map(function (preset) {
          return el("button", {
            type: "button",
            className: "preset-chip" + (state.wwydPresetId === preset.id ? " is-active" : ""),
            text: preset.label,
            onClick: function () {
              loadWWYDPreset(preset.id);
              renderAll();
            },
          });
        })
      )),
    ]));

    // 4-suit visual tile grid (37 tiles)
    const grid = el("div", { className: "palette-grid" });
    for (let s = 0; s < PALETTE_ROWS.length; s++) {
      const suitTokens = PALETTE_ROWS[s];
      const tilesWrap = el("div", { className: "palette-tiles" });
      for (let i = 0; i < suitTokens.length; i++) {
        const tok = suitTokens[i];
        const rem = remainingForPalette(tok, usage);
        const disabled = rem <= 0;
        const remClass = "palette-rem" + (rem === 0 ? " is-zero" : rem === 1 ? " is-low" : "");
        const btn = el("button", {
          type: "button",
          className: "palette-tile" + (Solver.isRedToken(tok) ? " is-red5" : ""),
          disabled: disabled,
          title: tileName(tok, state.lang) + " (" + rem + ")",
          "aria-label": tileName(tok, state.lang),
          onClick: function () {
            if (disabled) return;
            pushWWYDUndo();
            if (state.wwydTarget === "hand") {
              if (state.wwydHand.length >= 14) {
                // Replace the 14th (tsumo) tile so users can test alternate draws with one click.
                state.wwydHand[13] = tok;
              } else {
                state.wwydHand.push(tok);
                if (state.wwydHand.length <= 13) {
                  state.wwydHand = Solver.sortTokens(state.wwydHand);
                }
              }
            } else {
              state.wwydVisible.push(tok);
            }
            state.wwydPresetId = "";
            state.wwydError = "";
            state.wwydLockedTile = null;
            renderAll();
          },
        }, [
          spriteImg(tok, "palette-tile-img", tileName(tok, state.lang)),
          el("span", { className: remClass, text: String(rem) }),
        ]);
        tilesWrap.appendChild(btn);
      }

      grid.appendChild(el("div", { className: "palette-suit-row" }, [
        el("span", { className: "suit-tag", text: tr.suitNames[s] }),
        tilesWrap,
      ]));
    }
    pickerCard.appendChild(grid);

    // Optional bidirectional MPSZ sync bar (semantic div wrapper)
    const handInput = el("input", {
      type: "text",
      className: "mpsz-input",
      value: Solver.formatTokensMPSZ(state.wwydHand),
      placeholder: "e.g. 456m24p45s1122233z",
      "aria-label": tr.mpszHandLabel,
    });
    const visInput = el("input", {
      type: "text",
      className: "mpsz-input",
      value: Solver.formatTokensMPSZ(state.wwydVisible),
      placeholder: "e.g. 3p5m",
      "aria-label": tr.mpszVisibleLabel,
    });

    function applyMPSZInputs() {
      try {
        const parsedHand = Solver.parseTiles(handInput.value);
        const parsedVis = Solver.parseTiles(visInput.value);
        if (parsedHand.total > 14) {
          throw new Error("Hand cannot exceed 14 tiles");
        }
        for (let k = 0; k < 34; k++) {
          if (parsedHand.counts[k] + parsedVis.counts[k] > 4) {
            throw new Error("Exceeds 4 copies of " + Solver.tileToCode(k));
          }
        }
        pushWWYDUndo();
        state.wwydHand = parsedHand.tokens;
        state.wwydVisible = parsedVis.tokens;
        state.wwydError = "";
        state.wwydPresetId = "";
        state.wwydLockedTile = null;
        renderAll();
      } catch (err) {
        state.wwydError = err.message;
        renderAll();
      }
    }

    handInput.addEventListener("keydown", function (ev) {
      if (ev.key === "Enter") applyMPSZInputs();
    });
    visInput.addEventListener("keydown", function (ev) {
      if (ev.key === "Enter") applyMPSZInputs();
    });

    pickerCard.appendChild(el("div", { className: "mpsz-sync-bar" }, [
      el("div", { className: "mpsz-field" }, [
        el("span", { className: "mpsz-label", text: tr.mpszHandLabel }),
        handInput,
      ]),
      el("div", { className: "mpsz-field" }, [
        el("span", { className: "mpsz-label", text: tr.mpszVisibleLabel }),
        visInput,
      ]),
      el("button", {
        type: "button",
        className: "btn-secondary",
        text: tr.mpszApply,
        onClick: applyMPSZInputs,
      }),
    ]));

    if (state.wwydError) {
      pickerCard.appendChild(el("div", { className: "mpsz-error", text: state.wwydError }));
    }

    panel.appendChild(pickerCard);

    // 2. Graphical WWYD Results Card
    const resultCard = el("div", { className: "jade-card" });
    if (!wwydAnalysis) {
      resultCard.appendChild(el("div", { className: "waiting-banner" }, [
        el("span", { text: tr.waitingPrompt(state.wwydHand.length) }),
        el("button", {
          type: "button",
          className: "hud-btn-primary",
          text: tr.random14,
          onClick: nextHandAction,
        }),
      ]));
      panel.appendChild(resultCard);
      return;
    }

    if (wwydAnalysis.mode === 13) {
      resultCard.appendChild(el("div", { className: "card-header" }, [
        el("div", null, [
          el("h2", { className: "card-title", text: tr.wwydResultTitle13 }),
          el("div", { className: "card-sub", text: tr.wwydResultSub13 }),
        ]),
        el("span", { className: "shanten-pill " + shantenClass(wwydAnalysis.shanten), text: shantenText(wwydAnalysis.shanten) }),
      ]));
      resultCard.appendChild(el("div", { className: "tray-summary", style: { marginBottom: "10px" } }, [
        el("span", {
          className: "cand-ukeire-num",
          text: tr.trayUkeireSummary(wwydAnalysis.ukeire_count, wwydAnalysis.ukeire_tiles.length),
        }),
      ]));
      resultCard.appendChild(renderUkeireMiniStrip(wwydAnalysis.ukeire_tiles));
      panel.appendChild(resultCard);
      return;
    }

    resultCard.appendChild(el("div", { className: "card-header" }, [
      el("div", null, [
        el("h2", { className: "card-title", text: tr.wwydResultTitle14 }),
        el("div", { className: "card-sub", text: tr.wwydResultSub14 }),
      ]),
      el("span", { className: "shanten-pill " + shantenClass(wwydAnalysis.shanten), text: shantenText(wwydAnalysis.shanten) }),
    ]));

    resultCard.appendChild(renderRankingBlock(wwydAnalysis, {
      handTokens: state.wwydHand,
      pickedTile: null,
      focusedTile: state.wwydLockedTile,
      showBacktrack: state.wwydShowBacktrack,
      onSelectTile: function (tileIdx) {
        state.wwydLockedTile = state.wwydLockedTile === tileIdx ? null : tileIdx;
        renderAll();
      },
      onToggleBacktrack: function () {
        state.wwydShowBacktrack = !state.wwydShowBacktrack;
        renderAll();
      },
    }));

    panel.appendChild(resultCard);
  }

  function renderAll() {
    const wwydAnalysis = state.mode === "wwyd" ? computeWWYDAnalysis() : null;
    renderTopHUD();
    renderOppWall();
    renderCenterPlaque(wwydAnalysis);
    renderRiver();
    renderUkeireTray(wwydAnalysis);
    renderHandRow(wwydAnalysis);

    const trainerPanel = document.getElementById("trainer-panel");
    const wwydPanel = document.getElementById("wwyd-panel");
    trainerPanel.classList.toggle("is-hidden", state.mode !== "trainer");
    wwydPanel.classList.toggle("is-hidden", state.mode !== "wwyd");

    if (state.mode === "trainer") {
      renderTrainerPanel();
    } else {
      renderWWYDPanel(wwydAnalysis);
    }
  }

  function nextHandAction() {
    state.handIndex++;
    state.roundIdx = (state.roundIdx + 1) % 8;
    const nextSeed = (state.seed * 1103515245 + 12345 + state.handIndex * 97) >>> 0;
    if (state.mode === "trainer") {
      dealTrainerHand(nextSeed);
    } else {
      const drill = Solver.generateDrill(nextSeed, state.redFives);
      pushWWYDUndo();
      state.wwydHand = drill.tokens.slice();
      state.wwydVisible = drill.visibleTokens.slice();
      state.wwydPresetId = "";
      state.wwydHoverTile = null;
      state.wwydLockedTile = null;
      state.wwydError = "";
    }
    renderAll();
  }

  // ==================== Event Wiring & Initial Query Parameters ====================
  function bindEvents() {
    document.getElementById("tab-trainer").addEventListener("click", function () {
      state.mode = "trainer";
      renderAll();
    });
    document.getElementById("tab-wwyd").addEventListener("click", function () {
      state.mode = "wwyd";
      renderAll();
    });
    document.getElementById("btn-red5").addEventListener("click", function () {
      state.redFives = !state.redFives;
      if (state.mode === "trainer") {
        dealTrainerHand(state.seed);
      }
      renderAll();
    });
    document.getElementById("btn-next").addEventListener("click", nextHandAction);
    document.getElementById("btn-lang-zh").addEventListener("click", function () {
      state.lang = "zh";
      renderAll();
    });
    document.getElementById("btn-lang-en").addEventListener("click", function () {
      state.lang = "en";
      renderAll();
    });

    document.addEventListener("keydown", function (ev) {
      if (ev.target && (ev.target.tagName === "INPUT" || ev.target.tagName === "TEXTAREA")) {
        return;
      }
      if (state.mode !== "trainer" || !state.drill) return;
      if (ev.key === "n" || ev.key === "N") {
        nextHandAction();
        return;
      }
      if (ev.key === "ArrowLeft" || ev.key === "ArrowRight") {
        ev.preventDefault();
        const len = state.drill.tokens.length;
        const cur = state.trainerHoveredIdx === null ? 0 : state.trainerHoveredIdx;
        state.trainerHoveredIdx = ev.key === "ArrowRight" ? (cur + 1) % len : (cur - 1 + len) % len;
        renderAll();
        return;
      }
      if ((ev.key === "Enter" || ev.key === " ") && state.chosenIdx === null && state.trainerHoveredIdx !== null) {
        ev.preventDefault();
        commitTrainerDiscard(state.trainerHoveredIdx);
      }
    });
  }

  function applyQueryParams() {
    if (typeof window === "undefined" || !window.location || !window.location.search) return;
    const params = new URLSearchParams(window.location.search);
    if (params.get("lang") === "en") state.lang = "en";
    if (params.get("lang") === "zh") state.lang = "zh";
    if (params.get("red5") === "0") state.redFives = false;

    const seedParam = params.get("seed");
    if (seedParam && /^\d+$/.test(seedParam)) {
      state.seed = parseInt(seedParam, 10);
    }

    dealTrainerHand(state.seed);
    loadWWYDPreset(params.get("preset") || "classic");
    state.wwydUndo = [];

    if (params.get("mode") === "wwyd") {
      state.mode = "wwyd";
      const h = params.get("hand");
      if (h) {
        try {
          state.wwydHand = Solver.parseTiles(h).tokens;
          state.wwydVisible = Solver.parseTiles(params.get("visible") || "").tokens;
          state.wwydPresetId = "";
        } catch (_) {
          // Keep preset fallback on invalid URL input.
        }
      }
    } else {
      state.mode = "trainer";
      const hoverParam = params.get("hover");
      if (hoverParam && /^\d+$/.test(hoverParam)) {
        const hi = parseInt(hoverParam, 10);
        if (hi >= 0 && hi < state.drill.tokens.length) {
          state.trainerHoveredIdx = hi;
        }
      }
      const discardParam = params.get("discard");
      if (discardParam && /^\d+$/.test(discardParam)) {
        const di = parseInt(discardParam, 10);
        if (di >= 0 && di < state.drill.tokens.length) {
          commitTrainerDiscard(di);
          return;
        }
      }
    }
  }

  function boot() {
    bindEvents();
    dealTrainerHand(state.seed);
    loadWWYDPreset("classic");
    state.wwydUndo = [];
    applyQueryParams();
    renderAll();
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", boot);
  } else {
    boot();
  }
})();
