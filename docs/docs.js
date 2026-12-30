/**
 * macup — Mature Editorial Documentation Interactions (/docs/)
 * Zero dependencies · Tokenized search · Auto-reveal tabs & <details> ·
 * WAI-ARIA tabs · Scroll-spy spine · Mobile Jump drawer · Deep-link support
 */

const root = document.documentElement;
const themeBtn = document.getElementById('btn-theme');
const topBtn = document.getElementById('doc-top-btn');
const emptyState = document.getElementById('doc-empty');
const emptyReset = document.getElementById('doc-empty-reset');

const searchInputs = Array.from(document.querySelectorAll('.doc-search__input'));
const searchClearBtns = Array.from(document.querySelectorAll('.doc-search__clear'));
const searchStatusBars = Array.from(document.querySelectorAll('.doc-search-status'));
const searchStatusTexts = Array.from(document.querySelectorAll('.doc-search-status__text'));
const searchResetBtns = Array.from(document.querySelectorAll('.doc-search-status__reset'));
const exampleChips = Array.from(document.querySelectorAll('.doc-example-chip'));

const jumpBtn = document.getElementById('doc-jump-btn');
const jumpLabel = document.getElementById('doc-jump-label');
const jumpMenu = document.getElementById('doc-jump-menu');
const jumpLinks = Array.from(document.querySelectorAll('.doc-jump-menu__link'));

const sections = Array.from(document.querySelectorAll('.doc-section'));
const tocLinks = Array.from(document.querySelectorAll('.doc-toc-link'));
const anchorBtns = Array.from(document.querySelectorAll('[data-copy-hash]'));
const copyCodeBtns = Array.from(document.querySelectorAll('.doc-copy-code'));
const tabGroups = Array.from(document.querySelectorAll('[data-tab-group]'));
const cliFilterBtns = Array.from(document.querySelectorAll('.doc-subfilter[data-cli-group]'));
const cliFilterNote = document.getElementById('cli-filter-note');
const cliRows = Array.from(document.querySelectorAll('#cli-table tbody tr[data-cli-group]'));
const startCards = Array.from(document.querySelectorAll('.doc-start-card'));

const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches ?? false;

let activeQuery = '';
let activeCliGroup = 'daily';
let activeSectionId = sections[0]?.id || '';
let activeMarkIndex = -1;

function currentMode() {
  return root.dataset.mode === 'light' ? 'light' : 'dark';
}

/* 1. Clipboard helper */
async function copyText(text) {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch (_) {}
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  let ok = false;
  try { ok = document.execCommand('copy'); } catch (_) {}
  ta.remove();
  return ok;
}

/* 2. Dark / Light Theme Toggle (shared with Home & Changelog) */
themeBtn?.addEventListener('click', () => {
  const next = currentMode() === 'dark' ? 'light' : 'dark';
  root.dataset.mode = next;
  try { localStorage.setItem('macup.mode', next); } catch (_) {}
});

/* 3. Copy Code Blocks & Hover-Reveal Section Anchors */
copyCodeBtns.forEach((btn) => {
  let timer = 0;
  btn.addEventListener('click', async () => {
    const pre = btn.closest('.doc-code')?.querySelector('pre');
    if (!pre) return;
    const raw = pre.dataset.rawCode ?? (pre.textContent || '').trim();
    await copyText(raw);
    const label = btn.querySelector('.doc-copy-code__label');
    if (label) label.textContent = 'Copied';
    btn.classList.add('is-copied');
    clearTimeout(timer);
    timer = setTimeout(() => {
      btn.classList.remove('is-copied');
      if (label) label.textContent = 'Copy';
    }, 1600);
  });
});

/* 3b. Real-Terminal Syntax Highlighting (Zero dependencies, pure DOM nodes) */
const SHELL_BINS = new Set([
  'macup', 'brew', 'aqua', 'mise', 'cat', 'go', 'git', 'cd', 'make', 'echo', 'local', 'test', 'sudo', 'chmod',
]);
const SHELL_SUBS = new Set([
  'install', 'upgrade', 'check', 'autopilot', 'schedule', 'daemon', 'rollback',
  'audit', 'adopt', 'pin', 'unpin', 'diff', 'snapshot', 'report', 'status',
  'settings', 'icons', 'doctor', 'config', 'touchid', 'completion', 'init',
  'clone', 'test', 'run', 'pause', 'resume', 'run-now', 'uninstall', 'edit',
  'show', 'list', 'preview', 'setup', 'history', 'providers', 'notify', 'open', 'g', 'use', 'plan', 'menubar', 'fleet', 'summary',
]);

function makeTok(cls, text) {
  if (!cls) return document.createTextNode(text);
  const s = document.createElement('span');
  s.className = cls;
  s.textContent = text;
  return s;
}

function appendShellLine(frag, line, addPrompt) {
  const trimmed = line.trim();
  if (!trimmed) return;
  if (trimmed.startsWith('#')) {
    frag.appendChild(makeTok('tok-comment', line));
    return;
  }

  // Split trailing inline comment outside quotes (` # ...`)
  let codePart = line;
  let commentPart = '';
  let inQ = '';
  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (inQ) {
      if (ch === inQ && line[i - 1] !== '\\') inQ = '';
    } else if (ch === '"' || ch === "'") {
      inQ = ch;
    } else if (ch === '#' && i > 0 && /\s/.test(line[i - 1])) {
      codePart = line.slice(0, i);
      commentPart = line.slice(i);
      break;
    }
  }

  if (addPrompt && !/^\s/.test(codePart) && !/^[a-zA-Z_][\w-]*\(\)/.test(trimmed) && trimmed !== '}') {
    const p = makeTok('tok-prompt', '$');
    p.setAttribute('aria-hidden', 'true');
    frag.appendChild(p);
  }

  // Tokenize shell line preserving whitespace
  const rx = /"[^"]*"|'[^']*'|<\w+>|2>\/dev\/null|&&|\|\||\||>>?|\$\{?[\w@*]+\}?|\$\(|\)|\[\[|\]\]|[{}();]|--?[\w-]+|[^\s"'<>|&;{}()]+|\s+/g;
  let wordIndex = 0;
  let m;
  while ((m = rx.exec(codePart)) !== null) {
    const tok = m[0];
    if (/^\s+$/.test(tok)) {
      frag.appendChild(document.createTextNode(tok));
      continue;
    }
    let cls = '';
    if (tok.startsWith('"') || tok.startsWith("'") || /^<\w+>$/.test(tok)) {
      cls = 'tok-str';
    } else if (/^(--?[\w-]+)$/.test(tok)) {
      cls = 'tok-flag';
    } else if (/^(\$|2>|&&|\|\||\||>|>>|\[\[|\]\]|[{}();])/.test(tok)) {
      cls = 'tok-var';
    } else if (wordIndex === 0 && (SHELL_BINS.has(tok) || tok.endsWith('()'))) {
      cls = 'tok-cmd';
    } else if (wordIndex > 0 && SHELL_BINS.has(tok)) {
      cls = 'tok-cmd';
    } else if (wordIndex > 0 && wordIndex <= 3 && SHELL_SUBS.has(tok)) {
      cls = 'tok-sub';
    } else if (/^~?\/[\w./-]+/.test(tok) || /^github\.com\//.test(tok) || /^HMarzban\//.test(tok)) {
      cls = 'tok-str';
    } else if (/^\d+[hmwd]?$/.test(tok)) {
      cls = 'tok-num';
    }
    frag.appendChild(makeTok(cls, tok));
    wordIndex++;
  }

  if (commentPart) frag.appendChild(makeTok('tok-comment', commentPart));
}

function appendTomlLine(frag, line) {
  const trimmed = line.trim();
  if (!trimmed) return;
  if (trimmed.startsWith('#')) {
    frag.appendChild(makeTok('tok-comment', line));
    return;
  }
  if (/^\[\[?[^\]]+\]\]?/.test(trimmed)) {
    frag.appendChild(makeTok('tok-section', line));
    return;
  }
  const eq = line.indexOf('=');
  if (eq === -1) {
    frag.appendChild(document.createTextNode(line));
    return;
  }

  const keyPart = line.slice(0, eq);
  let rest = line.slice(eq + 1);
  let commentPart = '';
  let inQ = '';
  for (let i = 0; i < rest.length; i++) {
    const ch = rest[i];
    if (inQ) {
      if (ch === inQ && rest[i - 1] !== '\\') inQ = '';
    } else if (ch === '"' || ch === "'") {
      inQ = ch;
    } else if (ch === '#') {
      commentPart = rest.slice(i);
      rest = rest.slice(0, i);
      break;
    }
  }

  frag.appendChild(makeTok('tok-key', keyPart));
  frag.appendChild(makeTok('tok-punct', '='));

  const valRx = /"[^"]*"|'[^']*'|\b(true|false)\b|-?\b\d+(?:\.\d+)?\b|[\[\],]|[^\s\[\],"']+/g;
  let last = 0;
  let m;
  while ((m = valRx.exec(rest)) !== null) {
    if (m.index > last) frag.appendChild(document.createTextNode(rest.slice(last, m.index)));
    const t = m[0];
    let cls = '';
    if (t.startsWith('"') || t.startsWith("'")) cls = 'tok-cmd';
    else if (t === 'true' || t === 'false' || /^-?\d/.test(t)) cls = 'tok-num';
    else if (/^[\[\],]$/.test(t)) cls = 'tok-punct';
    frag.appendChild(makeTok(cls, t));
    last = m.index + t.length;
  }
  if (last < rest.length) frag.appendChild(document.createTextNode(rest.slice(last)));
  if (commentPart) frag.appendChild(makeTok('tok-comment', commentPart));
}

function appendJsonLine(frag, line) {
  const rx = /"([^"\\]|\\.)*"\s*:|"([^"\\]|\\.)*"|\b(true|false|null)\b|-?\b\d+(?:\.\d+)?\b|[{}\[\],:]/g;
  let last = 0;
  let m;
  while ((m = rx.exec(line)) !== null) {
    if (m.index > last) frag.appendChild(document.createTextNode(line.slice(last, m.index)));
    const t = m[0];
    if (t.endsWith(':')) {
      frag.appendChild(makeTok('tok-key', t.slice(0, -1).trimEnd()));
      const ws = t.slice(0, -1).match(/\s*$/)?.[0] || '';
      if (ws) frag.appendChild(document.createTextNode(ws));
      frag.appendChild(makeTok('tok-punct', ':'));
    } else if (t.startsWith('"')) {
      frag.appendChild(makeTok('tok-cmd', t));
    } else if (/^-?\d|^(true|false|null)$/.test(t)) {
      frag.appendChild(makeTok('tok-num', t));
    } else {
      frag.appendChild(makeTok('tok-punct', t));
    }
    last = m.index + t.length;
  }
  if (last < line.length) frag.appendChild(document.createTextNode(line.slice(last)));
}

function highlightCodeBlocks() {
  document.querySelectorAll('.doc-code').forEach((wrap) => {
    const bar = wrap.querySelector('.doc-code__bar');
    const langEl = wrap.querySelector('.doc-code__lang');
    const pre = wrap.querySelector('pre');
    const code = pre?.querySelector('code');
    if (!pre || !code) return;

    // Add subtle macOS terminal dots to header bar once
    if (bar && langEl && !bar.querySelector('.doc-code__dots')) {
      const meta = document.createElement('div');
      meta.className = 'doc-code__meta';
      const dots = document.createElement('span');
      dots.className = 'doc-code__dots';
      dots.setAttribute('aria-hidden', 'true');
      dots.append(document.createElement('i'), document.createElement('i'), document.createElement('i'));
      langEl.parentNode?.insertBefore(meta, langEl);
      meta.append(dots, langEl);
    }

    const raw = (code.textContent || '').replace(/\n$/, '');
    pre.dataset.rawCode = raw;

    const langHint = (pre.dataset.lang || langEl?.textContent || '').toLowerCase();
    const isJson = langHint.startsWith('json');
    const isMixed = langHint.startsWith('toml / zsh') || langHint.startsWith('toml-zsh');
    const isToml = !isMixed && langHint.startsWith('toml');
    const isShell = !isJson && !isToml;

    const lines = raw.split('\n');
    const frag = document.createDocumentFragment();
    let mixedInShell = false;

    lines.forEach((line, idx) => {
      if (idx > 0) frag.appendChild(document.createTextNode('\n'));
      if (isJson) {
        appendJsonLine(frag, line);
      } else if (isMixed) {
        if (/^#\s*Zsh/i.test(line.trim())) mixedInShell = true;
        if (mixedInShell) appendShellLine(frag, line, false);
        else appendTomlLine(frag, line);
      } else if (isToml) {
        appendTomlLine(frag, line);
      } else if (isShell) {
        appendShellLine(frag, line, true);
      } else {
        frag.appendChild(document.createTextNode(line));
      }
    });

    code.textContent = '';
    code.appendChild(frag);
  });
}

anchorBtns.forEach((btn) => {
  let timer = 0;
  btn.addEventListener('click', async () => {
    const hash = btn.dataset.copyHash;
    if (!hash) return;
    const url = new URL(window.location.href);
    url.hash = hash;
    await copyText(url.toString());
    if (history.replaceState) history.replaceState(null, '', `#${hash}`);
    btn.textContent = 'Copied';
    btn.classList.add('is-copied');
    clearTimeout(timer);
    timer = setTimeout(() => {
      btn.classList.remove('is-copied');
      btn.textContent = '#';
    }, 1500);
  });
});

/* 4. WAI-ARIA Tabbed Panels (Direct Child Scoping for Nested Tab Groups) */
function selectTabInGroup(group, tabName) {
  const tablist = group.querySelector(':scope > .doc-tabs');
  if (!tablist) return;
  const tabs = Array.from(tablist.querySelectorAll(':scope > .doc-tab'));
  const panels = Array.from(group.querySelectorAll(':scope > .doc-tabpanel'));
  tabs.forEach((t) => {
    const on = t.dataset.tab === tabName;
    t.setAttribute('aria-selected', String(on));
    t.tabIndex = on ? 0 : -1;
  });
  panels.forEach((p) => {
    p.hidden = p.dataset.panel !== tabName;
  });
  if (group.dataset.tabGroup === 'reference' && activeSectionId === 'reference') {
    setActiveNav('reference', `#${tabName}`);
  }
}

tabGroups.forEach((group) => {
  const tablist = group.querySelector(':scope > .doc-tabs');
  if (!tablist) return;
  const tabs = Array.from(tablist.querySelectorAll(':scope > .doc-tab'));
  tabs.forEach((tab) => {
    const panel = group.querySelector(`:scope > .doc-tabpanel[data-panel="${tab.dataset.tab}"]`);
    if (!panel) return;
    tab.id ||= `tab-${tab.dataset.tab}`;
    panel.id ||= `panel-${tab.dataset.tab}`;
    panel.setAttribute('role', 'tabpanel');
    panel.setAttribute('aria-labelledby', tab.id);
    tab.setAttribute('aria-controls', panel.id);
  });
  tabs.forEach((tab, idx) => {
    tab.tabIndex = tab.getAttribute('aria-selected') === 'true' ? 0 : -1;
    tab.addEventListener('click', () => selectTabInGroup(group, tab.dataset.tab || ''));
    tab.addEventListener('keydown', (e) => {
      let nextIdx = -1;
      if (e.key === 'ArrowRight') nextIdx = (idx + 1) % tabs.length;
      else if (e.key === 'ArrowLeft') nextIdx = (idx - 1 + tabs.length) % tabs.length;
      else if (e.key === 'Home') nextIdx = 0;
      else if (e.key === 'End') nextIdx = tabs.length - 1;
      if (nextIdx !== -1) {
        e.preventDefault();
        const nextTab = tabs[nextIdx];
        selectTabInGroup(group, nextTab.dataset.tab || '');
        nextTab.focus();
      }
    });
  });
});

/* 5. CLI Subcommand Filter (Smartly yields to active search) */
function applyCliGroupFilter(terms = []) {
  const searching = terms.length > 0;
  let visible = 0;
  cliRows.forEach((row) => {
    const grpOk = searching || activeCliGroup === 'all' || row.dataset.cliGroup === activeCliGroup;
    const text = (row.textContent || '').toLowerCase();
    const textOk = !searching || terms.every((t) => text.includes(t));
    row.hidden = !(grpOk && textOk);
    if (!row.hidden) visible++;
  });
  if (cliFilterNote) {
    if (searching) {
      cliFilterNote.textContent = `Searching all ${cliRows.length} commands (${visible} shown)`;
      cliFilterNote.hidden = false;
    } else {
      cliFilterNote.hidden = true;
    }
  }
}

cliFilterBtns.forEach((btn) => {
  btn.addEventListener('click', () => {
    const grp = btn.dataset.cliGroup || 'all';
    activeCliGroup = grp;
    cliFilterBtns.forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.cliGroup === activeCliGroup)));
    applyCliGroupFilter(getQueryTerms(activeQuery));
  });
});

/* 6. Tokenized Search, Safe Highlighting & Progressive Disclosure Auto-Reveal */
function getQueryTerms(raw) {
  return raw.trim().toLowerCase().split(/\s+/).filter(Boolean);
}

function clearHighlights(container) {
  container.querySelectorAll('mark.doc-mark').forEach((mark) => {
    const parent = mark.parentNode;
    if (!parent) return;
    parent.replaceChild(document.createTextNode(mark.textContent || ''), mark);
    parent.normalize();
  });
}

function escapeRegExp(s) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function highlightTerms(container, terms) {
  if (!terms.length) return 0;
  const rx = new RegExp(`(${terms.map(escapeRegExp).join('|')})`, 'gi');
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      if (!node.nodeValue || !node.nodeValue.trim()) return NodeFilter.FILTER_REJECT;
      const p = node.parentElement;
      if (!p || p.tagName === 'MARK' || p.classList.contains('tok-prompt') || p.closest('.doc-anchor-btn, .doc-copy-code, .doc-tabs, .doc-subfilters, .doc-disclosure__meta')) {
        return NodeFilter.FILTER_REJECT;
      }
      rx.lastIndex = 0;
      return rx.test(node.nodeValue) ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_REJECT;
    },
  });

  const nodes = [];
  let cur = walker.nextNode();
  while (cur) {
    nodes.push(cur);
    cur = walker.nextNode();
  }

  let hits = 0;
  nodes.forEach((textNode) => {
    const text = textNode.nodeValue || '';
    const frag = document.createDocumentFragment();
    let last = 0;
    rx.lastIndex = 0;
    let m = rx.exec(text);
    while (m) {
      if (m.index > last) frag.appendChild(document.createTextNode(text.slice(last, m.index)));
      const mark = document.createElement('mark');
      mark.className = 'doc-mark';
      mark.textContent = m[0];
      frag.appendChild(mark);
      hits++;
      last = m.index + m[0].length;
      if (m[0].length === 0) rx.lastIndex++;
      m = rx.exec(text);
    }
    if (last < text.length) frag.appendChild(document.createTextNode(text.slice(last)));
    textNode.parentNode?.replaceChild(frag, textNode);
  });
  return hits;
}

function syncSearchInputs(val) {
  searchInputs.forEach((inp) => {
    if (inp.value !== val) inp.value = val;
    inp.closest('.doc-search')?.classList.toggle('has-value', val.length > 0);
  });
}

function applySearch() {
  const q = activeQuery.trim();
  const terms = getQueryTerms(q);
  const searching = terms.length > 0;
  activeMarkIndex = -1;

  // Hide the "Start Here" chooser while actively searching so results appear immediately
  const startGrid = document.querySelector('.doc-start-grid');
  if (startGrid) startGrid.hidden = searching;

  let visibleSections = 0;
  let totalHits = 0;

  sections.forEach((sec) => {
    sec.classList.remove('reveal');
    clearHighlights(sec);

    // Clear previous match badges on tabs & disclosures
    sec.querySelectorAll('.doc-tab').forEach((t) => t.classList.remove('has-match'));
    sec.querySelectorAll('.doc-disclosure__match').forEach((b) => { b.hidden = true; b.textContent = ''; });

    const tocLinksForSec = tocLinks.filter((l) => l.dataset.target === sec.id);
    if (!searching) {
      sec.hidden = false;
      visibleSections++;
      sec.querySelectorAll('details[data-search-opened="true"]').forEach((d) => {
        d.open = false;
        delete d.dataset.searchOpened;
      });
      sec.querySelectorAll('table:not(#cli-table) tbody tr, .doc-check').forEach((el) => { el.hidden = false; });
      tocLinksForSec.forEach((l) => l.classList.remove('is-dimmed'));
      return;
    }

    const secText = (sec.textContent || '').toLowerCase();
    const secMatches = terms.every((t) => secText.includes(t));
    sec.hidden = !secMatches;
    tocLinksForSec.forEach((l) => l.classList.toggle('is-dimmed', !secMatches));

    if (!secMatches) return;
    visibleSections++;

    // Handle nested tab groups bottom-up / top-down so matching panels become active & badged
    sec.querySelectorAll('[data-tab-group]').forEach((group) => {
      const tablist = group.querySelector(':scope > .doc-tabs');
      const panels = Array.from(group.querySelectorAll(':scope > .doc-tabpanel'));
      if (!tablist || !panels.length) return;
      let firstMatchName = '';
      let activeStillMatches = false;
      panels.forEach((panel) => {
        const pText = (panel.textContent || '').toLowerCase();
        const hit = terms.every((t) => pText.includes(t));
        const tabBtn = tablist.querySelector(`:scope > .doc-tab[data-tab="${panel.dataset.panel}"]`);
        if (tabBtn) tabBtn.classList.toggle('has-match', hit);
        if (hit) {
          if (!firstMatchName) firstMatchName = panel.dataset.panel || '';
          if (!panel.hidden) activeStillMatches = true;
        }
      });
      if (!activeStillMatches && firstMatchName) {
        selectTabInGroup(group, firstMatchName);
      }
    });

    // Auto-open matching <details> drawers and display match counts on <summary>
    sec.querySelectorAll('details.doc-disclosure').forEach((d) => {
      const dText = (d.textContent || '').toLowerCase();
      const dMatch = terms.every((t) => dText.includes(t));
      if (dMatch) {
        if (!d.open) {
          d.open = true;
          d.dataset.searchOpened = 'true';
        }
      } else if (d.dataset.searchOpened === 'true') {
        d.open = false;
        delete d.dataset.searchOpened;
      }
    });

    // Row-level narrowing inside tables (except #cli-table handled separately) & doctor checks
    sec.querySelectorAll('table:not(#cli-table) tbody').forEach((tbody) => {
      const rows = Array.from(tbody.querySelectorAll('tr'));
      const matchingRows = rows.filter((r) => terms.every((t) => (r.textContent || '').toLowerCase().includes(t)));
      rows.forEach((r) => { r.hidden = matchingRows.length > 0 && !matchingRows.includes(r); });
    });
    sec.querySelectorAll('.doc-checks').forEach((list) => {
      const items = Array.from(list.querySelectorAll('.doc-check'));
      const matching = items.filter((li) => terms.every((t) => (li.textContent || '').toLowerCase().includes(t)));
      items.forEach((li) => { li.hidden = matching.length > 0 && !matching.includes(li); });
    });

    totalHits += highlightTerms(sec, terms);

    // Update per-drawer hit badges
    sec.querySelectorAll('details.doc-disclosure').forEach((d) => {
      const badge = d.querySelector('.doc-disclosure__match');
      if (!badge) return;
      const bodyHits = d.querySelectorAll('.doc-disclosure__body mark.doc-mark').length;
      if (bodyHits > 0) {
        badge.textContent = bodyHits === 1 ? '1 match' : `${bodyHits} matches`;
        badge.hidden = false;
      }
    });
  });

  applyCliGroupFilter(terms);

  if (emptyState) emptyState.hidden = visibleSections > 0;
  searchStatusBars.forEach((bar) => { bar.hidden = !searching; });
  if (searching) {
    const sWord = visibleSections === 1 ? 'section' : 'sections';
    const hWord = totalHits === 1 ? 'match' : 'matches';
    const msg = `${totalHits} ${hWord} in ${visibleSections} ${sWord}`;
    searchStatusTexts.forEach((el) => { el.textContent = msg; });
  }

  syncActiveNavFromScroll();
}

function resetSearch() {
  activeQuery = '';
  syncSearchInputs('');
  applySearch();
}

function getVisibleSearchInput() {
  return searchInputs.find((inp) => inp.offsetParent !== null) || searchInputs[0];
}

searchInputs.forEach((inp) => {
  inp.addEventListener('input', () => {
    activeQuery = inp.value;
    syncSearchInputs(activeQuery);
    applySearch();
  });
  inp.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && activeQuery.trim()) {
      e.preventDefault();
      cycleSearchMark(e.shiftKey ? -1 : 1);
    }
  });
});

searchClearBtns.forEach((btn) => {
  btn.addEventListener('click', () => {
    resetSearch();
    getVisibleSearchInput()?.focus();
  });
});
searchResetBtns.forEach((btn) => btn.addEventListener('click', resetSearch));
emptyReset?.addEventListener('click', () => {
  resetSearch();
  getVisibleSearchInput()?.focus();
});

exampleChips.forEach((chip) => {
  chip.addEventListener('click', () => {
    activeQuery = chip.textContent?.trim() || '';
    syncSearchInputs(activeQuery);
    applySearch();
  });
});

function cycleSearchMark(delta) {
  const visibleMarks = Array.from(document.querySelectorAll('mark.doc-mark')).filter((m) => m.offsetParent !== null);
  if (!visibleMarks.length) return;
  visibleMarks.forEach((m) => m.classList.remove('is-current'));
  activeMarkIndex = (activeMarkIndex + delta + visibleMarks.length) % visibleMarks.length;
  const target = visibleMarks[activeMarkIndex];
  target.classList.add('is-current');
  target.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth', block: 'center' });
}

/* 7. Mobile Jump Drawer */
function setJumpMenuOpen(open) {
  if (!jumpBtn || !jumpMenu) return;
  jumpBtn.setAttribute('aria-expanded', String(open));
  jumpMenu.hidden = !open;
}

jumpBtn?.addEventListener('click', () => {
  setJumpMenuOpen(jumpBtn.getAttribute('aria-expanded') !== 'true');
});

jumpLinks.forEach((link) => {
  link.addEventListener('click', () => {
    setJumpMenuOpen(false);
    if (link.dataset.target) setActiveNav(link.dataset.target);
  });
});

document.addEventListener('click', (e) => {
  if (!jumpMenu || jumpMenu.hidden) return;
  if (!e.target.closest('.doc-mobile-bar')) setJumpMenuOpen(false);
});

/* 8. Scroll-Spy Sidebar TOC + Mobile Active Label */
function setActiveNav(id, specificHref = '') {
  if (!id) return;
  activeSectionId = id;
  tocLinks.forEach((l) => {
    const href = l.getAttribute('href') || '';
    const on = specificHref
      ? href === specificHref
      : (l.dataset.target === id && (id !== 'reference' || href === `#${getActiveRefTab()}`));
    l.classList.toggle('is-active', on);
    if (on) l.setAttribute('aria-current', 'true');
    else l.removeAttribute('aria-current');
  });
  jumpLinks.forEach((l) => {
    const href = l.getAttribute('href') || '';
    const on = specificHref
      ? href === specificHref
      : (l.dataset.target === id && (id !== 'reference' || href === `#${getActiveRefTab()}`));
    l.classList.toggle('is-active', on);
    if (on && jumpLabel) jumpLabel.textContent = l.textContent?.trim() || 'Sections';
  });
}

function getActiveRefTab() {
  const active = document.querySelector('[data-tab-group="reference"] > .doc-tabs > .doc-tab[aria-selected="true"]');
  return active?.dataset.tab || 'cli';
}

/* Wire sidebar TOC & mobile Jump links so clicking #cli/#config/#corporate/#security switches Reference tabs cleanly */
[...tocLinks, ...jumpLinks].forEach((link) => {
  link.addEventListener('click', (e) => {
    const href = link.getAttribute('href') || '';
    if (!href.startsWith('#')) return;
    e.preventDefault();
    setJumpMenuOpen(false);
    if (history.pushState) history.pushState(null, '', href);
    revealHashTarget(href, true);
  });
});

function syncActiveNavFromScroll() {
  const visible = sections.filter((s) => !s.hidden);
  if (!visible.length) return;
  const atBottom = window.scrollY > 40 && window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 24;
  let current = visible[0].id;
  if (atBottom) {
    current = visible[visible.length - 1].id;
  } else {
    const threshold = window.innerWidth < 1024 ? 130 : 120;
    for (const sec of visible) {
      if (sec.getBoundingClientRect().top <= threshold) current = sec.id;
      else break;
    }
  }
  setActiveNav(current);
}

let scrollRaf = 0;
window.addEventListener('scroll', () => {
  if (scrollRaf) return;
  scrollRaf = requestAnimationFrame(() => {
    scrollRaf = 0;
    syncActiveNavFromScroll();
    topBtn?.classList.toggle('is-visible', window.scrollY > 460);
  });
}, { passive: true });

topBtn?.addEventListener('click', () => {
  window.scrollTo({ top: 0, behavior: reducedMotion ? 'auto' : 'smooth' });
});

/* 9. Deep-Link Hash Auto-Reveal (Resolves tabs, nested tabs, & <details>) */
function revealHashTarget(hash, smooth = false) {
  const id = (hash || '').replace(/^#/, '');
  if (!id) return;
  const target = document.getElementById(id);
  if (!target) return;

  // Walk ancestors to activate any enclosing tabpanel and open any enclosing <details>
  let cur = target;
  while (cur && cur !== document.body) {
    if (cur.tagName === 'DETAILS') cur.open = true;
    if (cur.classList?.contains('doc-tabpanel')) {
      const group = cur.parentElement?.closest('[data-tab-group]');
      if (group && cur.dataset.panel) selectTabInGroup(group, cur.dataset.panel);
    }
    cur = cur.parentElement;
  }

  const enclosingSec = target.closest('.doc-section');
  if (enclosingSec?.id) {
    setActiveNav(enclosingSec.id);
  }
  const scrollTarget = target.classList.contains('doc-tabpanel') && enclosingSec ? enclosingSec : target;
  requestAnimationFrame(() => {
    scrollTarget.scrollIntoView({ behavior: smooth && !reducedMotion ? 'smooth' : 'auto', block: 'start' });
  });
}

window.addEventListener('hashchange', () => revealHashTarget(window.location.hash, true));

startCards.forEach((card) => {
  card.addEventListener('click', (e) => {
    const href = card.getAttribute('href');
    if (href && href.startsWith('#')) {
      e.preventDefault();
      if (history.pushState) history.pushState(null, '', href);
      revealHashTarget(href, true);
    }
  });
});

/* 10. Keyboard Shortcuts: '/' or Cmd/Ctrl+K Search, 'Esc' Clear, 'j'/'k' Step Sections */
function stepSection(delta) {
  const visible = sections.filter((s) => !s.hidden);
  if (!visible.length) return;
  const idx = Math.max(0, visible.findIndex((s) => s.id === activeSectionId));
  const next = visible[Math.min(visible.length - 1, Math.max(0, idx + delta))];
  if (!next) return;
  setActiveNav(next.id);
  next.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth', block: 'start' });
}

window.addEventListener('keydown', (e) => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault();
    const inp = getVisibleSearchInput();
    inp?.focus();
    inp?.select();
    return;
  }
  if (e.metaKey || e.ctrlKey || e.altKey) return;

  const tag = document.activeElement?.tagName;
  const typing = tag === 'INPUT' || tag === 'TEXTAREA' || document.activeElement?.isContentEditable;

  if (e.key === '/' && !typing) {
    e.preventDefault();
    const inp = getVisibleSearchInput();
    inp?.focus();
    inp?.select();
    return;
  }

  if (e.key === 'Escape') {
    if (jumpMenu && !jumpMenu.hidden) {
      setJumpMenuOpen(false);
      jumpBtn?.focus();
      return;
    }
    if (typing) {
      if (activeQuery) resetSearch();
      else document.activeElement?.blur();
    } else if (activeQuery) {
      resetSearch();
    }
    return;
  }

  if (typing) return;
  if (e.key === 'j') stepSection(1);
  else if (e.key === 'k') stepSection(-1);
});

/* 11. Live GitHub Star Count (shared session cache) */
function formatStars(n) {
  if (n >= 1000) return `${(n / 1000).toFixed(n >= 10000 ? 0 : 1).replace(/\.0$/, '')}k`;
  return String(n);
}

async function hydrateStarCount() {
  const host = window.location.hostname;
  if (!host || host === 'localhost' || host === '127.0.0.1' || host === '::1') return;
  const el = document.getElementById('star-count');
  if (!el) return;

  const cacheKey = 'macup.ghStars.v1';
  try {
    const cached = JSON.parse(sessionStorage.getItem(cacheKey) || 'null');
    if (cached && Date.now() - cached.ts < 600_000 && cached.count > 0) {
      el.textContent = formatStars(cached.count);
      el.hidden = false;
      return;
    }
  } catch (_) {}

  try {
    const res = await fetch('https://api.github.com/repos/HMarzban/macup', {
      headers: { Accept: 'application/vnd.github+json' },
    });
    if (!res.ok) return;
    const data = await res.json();
    const count = Number(data?.stargazers_count || 0);
    if (count > 0) {
      el.textContent = formatStars(count);
      el.hidden = false;
      try { sessionStorage.setItem(cacheKey, JSON.stringify({ count, ts: Date.now() })); } catch (_) {}
    }
  } catch (_) {}
}

/* Init */
highlightCodeBlocks();
applyCliGroupFilter();
if (window.location.hash) {
  revealHashTarget(window.location.hash, false);
} else {
  syncActiveNavFromScroll();
}
topBtn?.classList.toggle('is-visible', window.scrollY > 460);

if ('requestIdleCallback' in window) {
  requestIdleCallback(() => hydrateStarCount());
} else {
  setTimeout(() => hydrateStarCount(), 400);
}
