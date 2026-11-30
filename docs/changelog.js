/**
 * macup — Dedicated Changelog Page Interactions
 * Zero dependencies · Live search & highlight · Category filter · Scroll-spy rail
 */

const root = document.documentElement;
const themeBtn = document.getElementById('btn-theme');
const searchWrap = document.getElementById('cl-search');
const searchInput = document.getElementById('cl-search-input');
const searchClear = document.getElementById('cl-search-clear');
const filterBtns = Array.from(document.querySelectorAll('.cl-filter'));
const statusBar = document.getElementById('cl-status-bar');
const statusText = document.getElementById('cl-status-text');
const statusReset = document.getElementById('cl-status-reset');
const emptyState = document.getElementById('cl-empty');
const emptyReset = document.getElementById('cl-empty-reset');
const topBtn = document.getElementById('cl-top-btn');
const upgradeCopyBtn = document.getElementById('btn-copy-upgrade');
const upgradeCmdEl = document.getElementById('upgrade-cmd');

const releases = Array.from(document.querySelectorAll('.release'));
const railLinks = Array.from(document.querySelectorAll('.cl-rail__link'));
const stripChips = Array.from(document.querySelectorAll('.cl-version-chip'));
const copyLinkBtns = Array.from(document.querySelectorAll('[data-copy-hash]'));
const statFilterBtns = Array.from(document.querySelectorAll('.release__stat[data-filter-cat]'));

const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches ?? false;

let activeCategory = 'all';
let activeQuery = '';
let activeVersionId = releases[0]?.id || '';
let copyUpgradeTimer = 0;

function currentMode() {
  return root.dataset.mode === 'light' ? 'light' : 'dark';
}

/* 1. Clipboard helper with secure fallback */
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

/* 2. Dark / Light Theme Toggle (synced with landing page via localStorage['macup.mode']) */
themeBtn?.addEventListener('click', () => {
  const next = currentMode() === 'dark' ? 'light' : 'dark';
  root.dataset.mode = next;
  try { localStorage.setItem('macup.mode', next); } catch (_) {}
});

/* 3. Copy Upgrade Command & Per-Release Permalink */
upgradeCopyBtn?.addEventListener('click', async () => {
  const cmd = upgradeCmdEl?.textContent?.trim() || 'brew upgrade --cask macup';
  await copyText(cmd);
  upgradeCopyBtn.classList.add('is-copied');
  clearTimeout(copyUpgradeTimer);
  copyUpgradeTimer = setTimeout(() => upgradeCopyBtn.classList.remove('is-copied'), 1700);
});

copyLinkBtns.forEach((btn) => {
  let timer = 0;
  btn.addEventListener('click', async () => {
    const hash = btn.dataset.copyHash;
    if (!hash) return;
    const url = new URL(window.location.href);
    url.hash = hash;
    await copyText(url.toString());
    if (history.replaceState) {
      history.replaceState(null, '', `#${hash}`);
    }
    const label = btn.querySelector('.release__action-label');
    if (label) label.textContent = 'Copied';
    btn.classList.add('is-copied');
    clearTimeout(timer);
    timer = setTimeout(() => {
      btn.classList.remove('is-copied');
      if (label) label.textContent = 'Copy link';
    }, 1600);
  });
});

/* 4. Safe DOM Text Highlighting (zero innerHTML mutation) */
function clearHighlights(container) {
  const marks = container.querySelectorAll('mark.cl-mark');
  marks.forEach((mark) => {
    const parent = mark.parentNode;
    if (!parent) return;
    parent.replaceChild(document.createTextNode(mark.textContent || ''), mark);
    parent.normalize();
  });
}

function highlightMatches(container, query) {
  if (!query) return;
  const lower = query.toLowerCase();
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      if (!node.nodeValue || !node.nodeValue.trim()) return NodeFilter.FILTER_REJECT;
      const p = node.parentElement;
      if (!p || p.tagName === 'MARK' || p.closest('.release__actions')) return NodeFilter.FILTER_REJECT;
      return node.nodeValue.toLowerCase().includes(lower)
        ? NodeFilter.FILTER_ACCEPT
        : NodeFilter.FILTER_REJECT;
    },
  });

  const nodes = [];
  let cur = walker.nextNode();
  while (cur) {
    nodes.push(cur);
    cur = walker.nextNode();
  }

  nodes.forEach((textNode) => {
    const text = textNode.nodeValue || '';
    const lowerText = text.toLowerCase();
    const frag = document.createDocumentFragment();
    let idx = 0;
    let pos = lowerText.indexOf(lower, idx);

    while (pos !== -1) {
      if (pos > idx) {
        frag.appendChild(document.createTextNode(text.slice(idx, pos)));
      }
      const mark = document.createElement('mark');
      mark.className = 'cl-mark';
      mark.textContent = text.slice(pos, pos + query.length);
      frag.appendChild(mark);
      idx = pos + query.length;
      pos = lowerText.indexOf(lower, idx);
    }

    if (idx < text.length) {
      frag.appendChild(document.createTextNode(text.slice(idx)));
    }
    textNode.parentNode?.replaceChild(frag, textNode);
  });
}

/* 5. Category & Search Filtering */
function applyFilters() {
  const q = activeQuery.trim();
  const qLower = q.toLowerCase();
  const isFiltered = activeCategory !== 'all' || q.length > 0;

  let visibleReleases = 0;
  let visibleEntries = 0;

  releases.forEach((rel) => {
    clearHighlights(rel);

    // Match release-wide only when querying a version number (e.g. "v6.1" or "5.0");
    // feature/flag queries filter strictly to matching change entries.
    const verText = (rel.querySelector('.release__ver')?.textContent || '').toLowerCase();
    const headerMatches = qLower.length > 0 && verText.includes(qLower);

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
        const titleMatches = qLower.length > 0 && (titleEl?.textContent || '').toLowerCase().includes(qLower);
        const subItems = Array.from(grp.querySelectorAll('.cl-item'));
        let grpVisible = 0;

        subItems.forEach((item) => {
          const match = !qLower || headerMatches || titleMatches || (item.textContent || '').toLowerCase().includes(qLower);
          item.hidden = !match;
          if (match) {
            grpVisible++;
            if (q) highlightMatches(item, q);
          }
        });

        grp.hidden = grpVisible === 0;
        if (grpVisible > 0) {
          secVisible += grpVisible;
          if (q && titleEl) highlightMatches(titleEl, q);
        }
      });

      directItems.forEach((item) => {
        const match = !qLower || headerMatches || (item.textContent || '').toLowerCase().includes(qLower);
        item.hidden = !match;
        if (match) {
          secVisible++;
          if (q) highlightMatches(item, q);
        }
      });

      sec.hidden = secVisible === 0;
      relVisibleEntries += secVisible;
    });

    const relVisible = relVisibleEntries > 0;
    rel.hidden = !relVisible;
    if (relVisible) {
      visibleReleases++;
      visibleEntries += relVisibleEntries;
      if (q) {
        const titleEl = rel.querySelector('.release__title');
        const summaryEl = rel.querySelector('.release__summary');
        if (titleEl) highlightMatches(titleEl, q);
        if (summaryEl) highlightMatches(summaryEl, q);
      }
    }

    const navLink = railLinks.find((l) => l.dataset.target === rel.id);
    if (navLink) navLink.classList.toggle('is-dimmed', !relVisible);
    const chip = stripChips.find((c) => c.dataset.target === rel.id);
    if (chip) chip.hidden = !relVisible;
  });

  if (emptyState) emptyState.hidden = visibleReleases > 0;

  if (statusBar && statusText) {
    if (!isFiltered) {
      statusBar.hidden = true;
    } else {
      statusBar.hidden = false;
      const parts = [];
      if (activeCategory !== 'all') parts.push(`category: ${activeCategory}`);
      if (q) parts.push(`query: "${q}"`);
      const entryWord = visibleEntries === 1 ? 'change' : 'changes';
      const relWord = visibleReleases === 1 ? 'release' : 'releases';
      statusText.textContent = `Showing ${visibleEntries} ${entryWord} across ${visibleReleases} ${relWord} (${parts.join(' · ')})`;
    }
  }

  syncActiveNavFromScroll();
  syncAllStripOverflows();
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
  if (searchInput) searchInput.value = '';
  searchWrap?.classList.remove('has-value');
  setCategory('all');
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

searchInput?.addEventListener('input', () => {
  activeQuery = searchInput.value;
  searchWrap?.classList.toggle('has-value', activeQuery.length > 0);
  applyFilters();
});

searchClear?.addEventListener('click', () => {
  if (!searchInput) return;
  searchInput.value = '';
  activeQuery = '';
  searchWrap?.classList.remove('has-value');
  applyFilters();
  searchInput.focus();
});

statusReset?.addEventListener('click', resetFilters);
emptyReset?.addEventListener('click', () => {
  resetFilters();
  searchInput?.focus();
});

/* 6. Scroll-Spy Active Version Rail & Mobile Version Strip */
function setActiveNav(id) {
  if (!id || id === activeVersionId) return;
  activeVersionId = id;
  railLinks.forEach((l) => {
    const on = l.dataset.target === id;
    l.classList.toggle('is-active', on);
    if (on) l.setAttribute('aria-current', 'true');
    else l.removeAttribute('aria-current');
  });
  stripChips.forEach((c) => {
    const on = c.dataset.target === id;
    c.classList.toggle('is-active', on);
    if (on) {
      c.setAttribute('aria-current', 'true');
      c.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth', inline: 'nearest', block: 'nearest' });
    } else {
      c.removeAttribute('aria-current');
    }
  });
}

function syncActiveNavFromScroll() {
  const visible = releases.filter((r) => !r.hidden);
  if (visible.length === 0) return;
  const threshold = 160;
  let current = visible[0].id;
  for (const rel of visible) {
    const rect = rel.getBoundingClientRect();
    if (rect.top <= threshold) {
      current = rel.id;
    } else {
      break;
    }
  }
  setActiveNav(current);
}

let scrollRaf = 0;
function onScroll() {
  if (scrollRaf) return;
  scrollRaf = requestAnimationFrame(() => {
    scrollRaf = 0;
    syncActiveNavFromScroll();
    topBtn?.classList.toggle('is-visible', window.scrollY > 420);
  });
}

window.addEventListener('scroll', onScroll, { passive: true });
topBtn?.addEventListener('click', () => {
  window.scrollTo({ top: 0, behavior: reducedMotion ? 'auto' : 'smooth' });
});

/* 7. Keyboard Navigation: '/' Search, 'Esc' Clear, 'j'/'k' Step Releases */
function stepRelease(delta) {
  const visible = releases.filter((r) => !r.hidden);
  if (visible.length === 0) return;
  const idx = Math.max(0, visible.findIndex((r) => r.id === activeVersionId));
  const next = visible[Math.min(visible.length - 1, Math.max(0, idx + delta))];
  if (!next) return;
  setActiveNav(next.id);
  next.scrollIntoView({ behavior: reducedMotion ? 'auto' : 'smooth', block: 'start' });
}

window.addEventListener('keydown', (e) => {
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  const tag = document.activeElement?.tagName;
  const typing = tag === 'INPUT' || tag === 'TEXTAREA' || document.activeElement?.isContentEditable;

  if (e.key === '/' && !typing) {
    e.preventDefault();
    searchInput?.focus();
    searchInput?.select();
    return;
  }

  if (e.key === 'Escape') {
    if (typing) {
      if (activeQuery) {
        searchInput.value = '';
        activeQuery = '';
        searchWrap?.classList.remove('has-value');
        applyFilters();
      } else {
        searchInput?.blur();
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

/* 8. Live GitHub Star Count (shared session cache with landing page) */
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

/* Horizontal Scroll Edge Fades for Mobile Filter & Version Strips */
const scrollStrips = [
  document.querySelector('.cl-filters'),
  document.querySelector('.cl-version-strip'),
].filter(Boolean);

function updateStripOverflow(el) {
  if (!el) return;
  const maxScroll = el.scrollWidth - el.clientWidth;
  if (maxScroll <= 2) {
    el.dataset.overflow = 'none';
    return;
  }
  const atStart = el.scrollLeft <= 2;
  const atEnd = el.scrollLeft >= maxScroll - 2;
  if (atStart) el.dataset.overflow = 'right';
  else if (atEnd) el.dataset.overflow = 'left';
  else el.dataset.overflow = 'both';
}

function syncAllStripOverflows() {
  scrollStrips.forEach(updateStripOverflow);
}

scrollStrips.forEach((el) => {
  el.addEventListener('scroll', () => updateStripOverflow(el), { passive: true });
});

if (typeof ResizeObserver !== 'undefined') {
  const ro = new ResizeObserver(syncAllStripOverflows);
  scrollStrips.forEach((el) => ro.observe(el));
}

/* Init: sync exact item counts dynamically so badges never drift */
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
    const el = document.querySelector(`[data-count-for="${cat}"]`);
    if (el) el.textContent = String(n);
  });
}

syncCounts();
requestAnimationFrame(syncAllStripOverflows);
document.fonts?.ready?.then(syncAllStripOverflows);
if (window.location.hash) {
  const targetId = window.location.hash.slice(1);
  if (releases.some((r) => r.id === targetId)) {
    activeVersionId = '';
    setActiveNav(targetId);
  }
}
syncActiveNavFromScroll();
topBtn?.classList.toggle('is-visible', window.scrollY > 420);

if ('requestIdleCallback' in window) {
  requestIdleCallback(() => hydrateStarCount());
} else {
  setTimeout(() => hydrateStarCount(), 400);
}
