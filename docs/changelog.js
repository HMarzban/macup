/**
 * macup — Mature Editorial Changelog Interactions (/changelog/)
 * Zero dependencies · Tokenized search · Auto-reveal <details> ·
 * Category filters · Scroll-spy spine · Mobile Jump & Filter drawer
 */

const root = document.documentElement;
const themeBtn = document.getElementById('btn-theme');
const topBtn = document.getElementById('cl-top-btn');
const emptyState = document.getElementById('cl-empty');
const emptyReset = document.getElementById('cl-empty-reset');
const upgradeCopyBtn = document.getElementById('btn-copy-upgrade');
const upgradeCmdEl = document.getElementById('upgrade-cmd');

const searchInputs = Array.from(document.querySelectorAll('.cl-search__input'));
const searchClearBtns = Array.from(document.querySelectorAll('.cl-search__clear'));
const searchStatusBars = Array.from(document.querySelectorAll('.cl-search-status'));
const searchStatusTexts = Array.from(document.querySelectorAll('.cl-search-status__text'));
const searchResetBtns = Array.from(document.querySelectorAll('.cl-search-status__reset'));
const filterBtns = Array.from(document.querySelectorAll('.cl-filter'));
const exampleChips = Array.from(document.querySelectorAll('.cl-example-chip'));

const jumpBtn = document.getElementById('cl-jump-btn');
const jumpLabel = document.getElementById('cl-jump-label');
const jumpMenu = document.getElementById('cl-jump-menu');
const jumpLinks = Array.from(document.querySelectorAll('.cl-jump-menu__link'));

const releases = Array.from(document.querySelectorAll('.release'));
const railLinks = Array.from(document.querySelectorAll('.cl-rail__link'));
const anchorBtns = Array.from(document.querySelectorAll('[data-copy-hash]'));
const statFilterBtns = Array.from(document.querySelectorAll('.release__stat[data-filter-cat]'));

const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches ?? false;

let activeCategory = 'all';
let activeQuery = '';
let activeVersionId = releases[0]?.id || '';
let activeMarkIndex = -1;
let copyUpgradeTimer = 0;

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

/* 2. Dark / Light Theme Toggle (shared with Home & Docs) */
themeBtn?.addEventListener('click', () => {
  const next = currentMode() === 'dark' ? 'light' : 'dark';
  root.dataset.mode = next;
  try { localStorage.setItem('macup.mode', next); } catch (_) {}
});

/* 3. Copy Upgrade Command (pristine raw text, never copies '$') & '#' Permalinks */
upgradeCopyBtn?.addEventListener('click', async () => {
  const cmd = upgradeCmdEl?.dataset.rawCmd || 'brew upgrade --cask macup';
  await copyText(cmd);
  upgradeCopyBtn.classList.add('is-copied');
  clearTimeout(copyUpgradeTimer);
  copyUpgradeTimer = setTimeout(() => upgradeCopyBtn.classList.remove('is-copied'), 1700);
});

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

/* 4. Tokenized Search & Safe Highlighting */
function getQueryTerms(raw) {
  return raw.trim().toLowerCase().split(/\s+/).filter(Boolean);
}

function escapeRegExp(s) {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function clearHighlights(container) {
  container.querySelectorAll('mark.cl-mark').forEach((mark) => {
    const parent = mark.parentNode;
    if (!parent) return;
    parent.replaceChild(document.createTextNode(mark.textContent || ''), mark);
    parent.normalize();
  });
}

function highlightTerms(container, terms) {
  if (!terms.length) return 0;
  const rx = new RegExp(`(${terms.map(escapeRegExp).join('|')})`, 'gi');
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      if (!node.nodeValue || !node.nodeValue.trim()) return NodeFilter.FILTER_REJECT;
      const p = node.parentElement;
      if (!p || p.tagName === 'MARK' || p.closest('.cl-anchor-btn, .release__gh-link, .release__stats, .cl-disclosure__meta')) {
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
      mark.className = 'cl-mark';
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
    inp.closest('.cl-search')?.classList.toggle('has-value', val.length > 0);
  });
}

/* 5. Category & Multi-Word Search Filtering + Auto-Reveal <details> */
function applyFilters() {
  const q = activeQuery.trim();
  const terms = getQueryTerms(q);
  const searching = terms.length > 0;
  const isFiltered = activeCategory !== 'all' || searching;
  activeMarkIndex = -1;

  let visibleReleases = 0;
  let visibleEntries = 0;

  releases.forEach((rel) => {
    rel.classList.remove('reveal');
    clearHighlights(rel);

    const verText = (rel.querySelector('.release__id-group')?.textContent || '').toLowerCase();
    const versionMatches = searching && terms.every((t) => verText.includes(t));

    const sections = Array.from(rel.querySelectorAll('.cl-section'));
    let relVisibleEntries = 0;

    sections.forEach((sec) => {
      const cat = sec.dataset.section || '';
      const catAllowed = activeCategory === 'all' || cat === activeCategory;
      if (!catAllowed) {
        sec.hidden = true;
        return;
      }

      let secVisible = 0;
      const groups = Array.from(sec.querySelectorAll('.cl-group'));
      const directItems = Array.from(sec.querySelectorAll(':scope > .cl-list > .cl-item'));

      groups.forEach((grp) => {
        const titleEl = grp.querySelector('.cl-group__title');
        const titleText = (titleEl?.textContent || '').toLowerCase();
        const titleMatches = searching && terms.every((t) => titleText.includes(t));
        const subItems = Array.from(grp.querySelectorAll('.cl-item'));
        let grpVisible = 0;

        subItems.forEach((item) => {
          const combined = `${titleText} ${(item.textContent || '').toLowerCase()}`;
          const match = !searching || versionMatches || titleMatches || terms.every((t) => combined.includes(t));
          item.hidden = !match;
          if (match) {
            grpVisible++;
            if (searching) highlightTerms(item, terms);
          }
        });

        grp.hidden = grpVisible === 0;
        if (grpVisible > 0) {
          secVisible += grpVisible;
          if (searching && titleEl) highlightTerms(titleEl, terms);
        }
      });

      directItems.forEach((item) => {
        const txt = (item.textContent || '').toLowerCase();
        const match = !searching || versionMatches || terms.every((t) => txt.includes(t));
        item.hidden = !match;
        if (match) {
          secVisible++;
          if (searching) highlightTerms(item, terms);
        }
      });

      sec.hidden = secVisible === 0;
      const secCountEl = sec.querySelector('.cl-section__count');
      if (secCountEl) secCountEl.textContent = secVisible === 1 ? '1 item' : `${secVisible} items`;
      relVisibleEntries += secVisible;
    });

    const relVisible = relVisibleEntries > 0;
    rel.hidden = !relVisible;

    // Handle progressive disclosure drawer on older releases
    const drawer = rel.querySelector('details.cl-disclosure');
    const highlights = rel.querySelector('.release__highlights');
    if (drawer) {
      const badge = drawer.querySelector('.cl-disclosure__match');
      if (isFiltered && relVisible) {
        if (!drawer.open) {
          drawer.open = true;
          drawer.dataset.filterOpened = 'true';
        }
        if (highlights) highlights.hidden = true;
        if (badge) {
          badge.textContent = relVisibleEntries === 1 ? '1 change' : `${relVisibleEntries} changes`;
          badge.hidden = false;
        }
      } else {
        if (drawer.dataset.filterOpened === 'true') {
          drawer.open = false;
          delete drawer.dataset.filterOpened;
        }
        if (highlights) highlights.hidden = false;
        if (badge) {
          badge.hidden = true;
          badge.textContent = '';
        }
      }
    }

    if (relVisible) {
      visibleReleases++;
      visibleEntries += relVisibleEntries;
      if (searching) {
        const titleEl = rel.querySelector('.release__title');
        const summaryEl = rel.querySelector('.release__summary');
        if (titleEl) highlightTerms(titleEl, terms);
        if (summaryEl) highlightTerms(summaryEl, terms);
      }
    }

    const navLink = railLinks.find((l) => l.dataset.target === rel.id);
    if (navLink) navLink.classList.toggle('is-dimmed', !relVisible);
    const jLink = jumpLinks.find((l) => l.dataset.target === rel.id);
    if (jLink) jLink.hidden = !relVisible;
  });

  if (emptyState) emptyState.hidden = visibleReleases > 0;
  searchStatusBars.forEach((bar) => { bar.hidden = !isFiltered; });
  if (isFiltered) {
    const eWord = visibleEntries === 1 ? 'change' : 'changes';
    const rWord = visibleReleases === 1 ? 'version' : 'versions';
    const msg = `${visibleEntries} ${eWord} in ${visibleReleases} ${rWord}`;
    searchStatusTexts.forEach((el) => { el.textContent = msg; });
  }

  syncActiveNavFromScroll();
}

function setCategory(cat) {
  activeCategory = cat;
  filterBtns.forEach((btn) => {
    btn.setAttribute('aria-pressed', String(btn.dataset.category === cat));
  });
  applyFilters();
}

function resetFilters() {
  activeCategory = 'all';
  activeQuery = '';
  syncSearchInputs('');
  setCategory('all');
}

function getVisibleSearchInput() {
  return searchInputs.find((inp) => inp.offsetParent !== null) || searchInputs[0];
}

filterBtns.forEach((btn) => {
  btn.addEventListener('click', () => {
    const cat = btn.dataset.category || 'all';
    setCategory(cat === activeCategory && cat !== 'all' ? 'all' : cat);
  });
});

statFilterBtns.forEach((btn) => {
  btn.addEventListener('click', () => {
    const cat = btn.dataset.filterCat || 'all';
    setCategory(cat === activeCategory ? 'all' : cat);
  });
});

searchInputs.forEach((inp) => {
  inp.addEventListener('input', () => {
    activeQuery = inp.value;
    syncSearchInputs(activeQuery);
    applyFilters();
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
    activeQuery = '';
    syncSearchInputs('');
    applyFilters();
    getVisibleSearchInput()?.focus();
  });
});
searchResetBtns.forEach((btn) => btn.addEventListener('click', resetFilters));
emptyReset?.addEventListener('click', () => {
  resetFilters();
  getVisibleSearchInput()?.focus();
});
exampleChips.forEach((chip) => {
  chip.addEventListener('click', () => {
    activeCategory = 'all';
    filterBtns.forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.category === 'all')));
    activeQuery = chip.textContent?.trim() || '';
    syncSearchInputs(activeQuery);
    applyFilters();
  });
});

function cycleSearchMark(delta) {
  const visibleMarks = Array.from(document.querySelectorAll('mark.cl-mark')).filter((m) => m.offsetParent !== null);
  if (!visibleMarks.length) return;
  visibleMarks.forEach((m) => m.classList.remove('is-current'));
  activeMarkIndex = (activeMarkIndex + delta + visibleMarks.length) % visibleMarks.length;
  const target = visibleMarks[activeMarkIndex];
  target.classList.add('is-current');
  target.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth', block: 'center' });
}

/* 6. Mobile Jump & Filter Drawer */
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
  if (!e.target.closest('.cl-mobile-bar')) setJumpMenuOpen(false);
});

/* 7. Scroll-Spy Spine Rail + Bottom-of-Page Detection */
function setActiveNav(id) {
  if (!id || id === activeVersionId) return;
  activeVersionId = id;
  railLinks.forEach((l) => {
    const on = l.dataset.target === id;
    l.classList.toggle('is-active', on);
    if (on) l.setAttribute('aria-current', 'true');
    else l.removeAttribute('aria-current');
  });
  jumpLinks.forEach((l) => {
    const on = l.dataset.target === id;
    l.classList.toggle('is-active', on);
    if (on && jumpLabel) jumpLabel.textContent = id;
  });
}

function syncActiveNavFromScroll() {
  const visible = releases.filter((r) => !r.hidden);
  if (!visible.length) return;
  const atBottom = window.scrollY > 40 && window.innerHeight + window.scrollY >= document.documentElement.scrollHeight - 24;
  let current = visible[0].id;
  if (atBottom) {
    current = visible[visible.length - 1].id;
  } else {
    const threshold = window.innerWidth < 1024 ? 130 : 120;
    for (const rel of visible) {
      if (rel.getBoundingClientRect().top <= threshold) current = rel.id;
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

/* 8. Keyboard Shortcuts: '/' or Cmd/Ctrl+K Search, 'Esc' Clear, 'j'/'k' Step Releases */
function stepRelease(delta) {
  const visible = releases.filter((r) => !r.hidden);
  if (!visible.length) return;
  const idx = Math.max(0, visible.findIndex((r) => r.id === activeVersionId));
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
      if (activeQuery) {
        activeQuery = '';
        syncSearchInputs('');
        applyFilters();
      } else {
        document.activeElement?.blur();
      }
    } else if (activeCategory !== 'all' || activeQuery) {
      resetFilters();
    }
    return;
  }

  if (typing) return;
  if (e.key === 'j') stepRelease(1);
  else if (e.key === 'k') stepRelease(-1);
});

/* 9. Dynamic Exact Item Counts */
function syncCounts() {
  const totals = { all: 0, added: 0, changed: 0, security: 0, fixed: 0 };
  releases.forEach((rel) => {
    rel.querySelectorAll('.cl-section').forEach((sec) => {
      const cat = sec.dataset.section || '';
      const n = sec.querySelectorAll('.cl-item').length;
      if (cat in totals) totals[cat] += n;
      totals.all += n;
      const label = sec.querySelector('.cl-section__count');
      if (label) label.textContent = n === 1 ? '1 item' : `${n} items`;
    });
  });
  Object.entries(totals).forEach(([cat, n]) => {
    document.querySelectorAll(`[data-count-for="${cat}"]`).forEach((el) => {
      el.textContent = String(n);
    });
  });
}

/* 10. Live GitHub Star Count (shared session cache) */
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
syncCounts();
if (window.location.hash) {
  const targetId = window.location.hash.slice(1);
  const targetEl = document.getElementById(targetId);
  if (targetEl && releases.includes(targetEl)) {
    activeVersionId = '';
    setActiveNav(targetId);
    const drawer = targetEl.querySelector('details.cl-disclosure');
    if (drawer) drawer.open = true;
  }
}
syncActiveNavFromScroll();
topBtn?.classList.toggle('is-visible', window.scrollY > 460);

if ('requestIdleCallback' in window) {
  requestIdleCallback(() => hydrateStarCount());
} else {
  setTimeout(() => hydrateStarCount(), 400);
}
