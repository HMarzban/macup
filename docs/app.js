/**
 * macup — Minimal Single-Viewport Splash Micro-Interactions
 * Zero dependencies · Instant image preload · Keyboard-aware Lightbox
 */

const VIEW_ORDER = ['overview', 'dag', 'autopilot', 'settings'];

const VIEWS = {
  overview: {
    dark: './preview.png',
    light: './preview-light.png',
    w: 2150,
    h: 2268,
    caption: '7-tab report · 5 parallel lanes, triage & system health',
    alt: 'macup v6.0.0 overview report showing parallel macOS updates, system health, and 5-lane timeline',
  },
  dag: {
    dark: './preview-dag.png',
    light: './preview-dag.png',
    w: 2510,
    h: 1598,
    caption: 'Live EWMA DAG · concurrent lanes with split-pane step logs',
    alt: 'macup v6.0.0 live 5-lane parallel DAG execution and step log inspector',
  },
  autopilot: {
    dark: './preview-autopilot.png',
    light: './preview-autopilot.png',
    w: 2150,
    h: 1300,
    caption: 'Autopilot Control Plane · 6 live TCC-free macOS environment guards',
    alt: 'macup v6.0.0 Autopilot control plane with TCC-free macOS environment guards',
  },
  settings: {
    dark: './preview-settings.png',
    light: './preview-settings.png',
    w: 2150,
    h: 1672,
    caption: 'Preferences Studio · 6 WCAG themes auto-calibrated to terminal RGB',
    alt: 'macup v6.0.0 Preferences and Theme Studio with 6 adaptive themes',
  },
};

const INSTALL_METHODS = {
  brew: {
    cmd: 'brew install HMarzban/tap/macup',
    note: 'Universal binary + completions',
  },
  go: {
    cmd: 'go install github.com/HMarzban/macup/cmd/macup@latest',
    note: 'Requires Go 1.26+',
  },
  source: {
    cmd: 'git clone https://github.com/HMarzban/macup.git && cd macup && make install',
    note: 'Atomic install to ~/.local/bin',
  },
};

const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches ?? false;

let activeView = 'overview';
let activeMethod = 'brew';
let swapTimer = 0;
let copyTimer = 0;

const root = document.documentElement;
const previewFrame = document.getElementById('preview-frame');
const previewImg = document.getElementById('preview-img');
const stageCaption = document.getElementById('stage-caption');
const switcher = document.getElementById('preview-switcher');
const switcherThumb = document.getElementById('switcher-thumb');
const switcherBtns = Array.from(switcher.querySelectorAll('.switcher__btn'));
const methodBtns = Array.from(document.querySelectorAll('[data-method]'));
const installPill = document.getElementById('install-pill');
const installCmdEl = document.getElementById('install-cmd');
const installNoteEl = document.getElementById('install-note');
const copyBtn = document.getElementById('btn-copy');
const themeBtn = document.getElementById('btn-theme');
const lightbox = document.getElementById('lightbox');
const lightboxImg = document.getElementById('lightbox-img');
const lightboxCaption = document.getElementById('lightbox-caption');
const lightboxClose = document.getElementById('lightbox-close');
const lightboxPrev = document.getElementById('lightbox-prev');
const lightboxNext = document.getElementById('lightbox-next');

function currentMode() {
  return root.dataset.mode === 'light' ? 'light' : 'dark';
}

function srcForView(view) {
  const v = VIEWS[view] || VIEWS.overview;
  return currentMode() === 'light' ? v.light : v.dark;
}

/* 1. Sliding Switcher Thumb (exact pixel width) */
function positionThumb() {
  const btn = switcherBtns.find((b) => b.dataset.view === activeView);
  if (!btn || !switcherThumb) return;
  switcherThumb.style.setProperty('--tx', `${btn.offsetLeft}px`);
  switcherThumb.style.setProperty('--tw', `${btn.offsetWidth}px`);
}

/* 2. Silky Preview Crossfade + Synchronized Caption */
function setView(view, animate = true) {
  if (!VIEWS[view]) return;
  activeView = view;
  const spec = VIEWS[view];
  const nextSrc = srcForView(view);

  if (previewFrame) previewFrame.dataset.view = view;
  switcherBtns.forEach((b) => {
    b.setAttribute('aria-selected', String(b.dataset.view === view));
  });
  positionThumb();

  const applySwap = () => {
    previewImg.src = nextSrc;
    previewImg.width = spec.w;
    previewImg.height = spec.h;
    previewImg.alt = spec.alt;
    stageCaption.textContent = spec.caption;
    if (!lightbox.hidden) {
      lightboxImg.src = nextSrc;
      lightboxImg.alt = spec.alt;
      lightboxCaption.textContent = spec.caption;
    }
  };

  if (!animate || reducedMotion) {
    applySwap();
    return;
  }

  clearTimeout(swapTimer);
  previewImg.classList.add('is-swapping');
  stageCaption.classList.add('is-swapping');
  swapTimer = setTimeout(() => {
    applySwap();
    requestAnimationFrame(() => {
      previewImg.classList.remove('is-swapping');
      stageCaption.classList.remove('is-swapping');
    });
  }, 125);
}

function stepView(delta) {
  const idx = VIEW_ORDER.indexOf(activeView);
  const next = VIEW_ORDER[(idx + delta + VIEW_ORDER.length) % VIEW_ORDER.length];
  setView(next, true);
}

switcherBtns.forEach((btn) => {
  btn.addEventListener('click', () => {
    if (btn.dataset.view !== activeView) setView(btn.dataset.view, true);
  });
});

/* 3. Install Method Switcher + Morphing Copy Action */
function setInstallMethod(method) {
  if (!INSTALL_METHODS[method]) return;
  activeMethod = method;
  const spec = INSTALL_METHODS[method];
  installCmdEl.textContent = spec.cmd;
  installNoteEl.textContent = spec.note;
  methodBtns.forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.method === method)));
  copyBtn.classList.remove('is-copied');
}

methodBtns.forEach((b) => b.addEventListener('click', () => setInstallMethod(b.dataset.method)));

async function copyInstall() {
  const text = INSTALL_METHODS[activeMethod].cmd;
  let ok = false;
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text);
      ok = true;
    }
  } catch (_) {}

  if (!ok) {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); } catch (_) {}
    ta.remove();
  }

  copyBtn.classList.add('is-copied');
  clearTimeout(copyTimer);
  copyTimer = setTimeout(() => copyBtn.classList.remove('is-copied'), 1700);
}

copyBtn.addEventListener('click', copyInstall);

if (!reducedMotion && installPill) {
  installPill.addEventListener('pointermove', (e) => {
    const r = installPill.getBoundingClientRect();
    installPill.style.setProperty('--mx', `${e.clientX - r.left}px`);
    installPill.style.setProperty('--my', `${e.clientY - r.top}px`);
  });
}

/* 4. Dark / Light Appearance Toggle */
themeBtn.addEventListener('click', () => {
  const next = currentMode() === 'dark' ? 'light' : 'dark';
  root.dataset.mode = next;
  try { localStorage.setItem('macup.mode', next); } catch (_) {}
  if (activeView === 'overview') {
    setView('overview', true);
  }
});

/* 5. Gentle Pointer Tilt on Preview Stage */
if (!reducedMotion && previewFrame) {
  previewFrame.addEventListener('pointermove', (e) => {
    if (e.pointerType !== 'mouse') return;
    const r = previewFrame.getBoundingClientRect();
    const nx = (e.clientX - r.left) / r.width - 0.5;
    const ny = (e.clientY - r.top) / r.height - 0.5;
    previewImg.style.setProperty('--rx', `${(-ny * 3.0).toFixed(2)}deg`);
    previewImg.style.setProperty('--ry', `${(nx * 4.0).toFixed(2)}deg`);
  });

  previewFrame.addEventListener('pointerleave', () => {
    previewImg.style.setProperty('--rx', '0deg');
    previewImg.style.setProperty('--ry', '0deg');
  });
}

/* 6. Lightbox with Prev / Next & Keyboard Navigation */
function openLightbox() {
  const spec = VIEWS[activeView];
  lightboxImg.src = srcForView(activeView);
  lightboxImg.alt = spec.alt;
  lightboxCaption.textContent = spec.caption;
  lightbox.hidden = false;
  lightboxClose.focus();
}

function closeLightbox() {
  lightbox.hidden = true;
  previewFrame.focus();
}

previewFrame.addEventListener('click', openLightbox);
previewFrame.addEventListener('keydown', (e) => {
  if (e.key === 'Enter' || e.key === ' ') {
    e.preventDefault();
    openLightbox();
  }
});

lightboxClose.addEventListener('click', closeLightbox);
lightboxPrev.addEventListener('click', () => stepView(-1));
lightboxNext.addEventListener('click', () => stepView(1));
lightbox.addEventListener('click', (e) => {
  if (e.target === lightbox) closeLightbox();
});

window.addEventListener('keydown', (e) => {
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  if (!lightbox.hidden) {
    if (e.key === 'Escape') { e.preventDefault(); closeLightbox(); }
    else if (e.key === 'ArrowRight') { e.preventDefault(); stepView(1); }
    else if (e.key === 'ArrowLeft') { e.preventDefault(); stepView(-1); }
    return;
  }
  if (e.key === 'ArrowRight') stepView(1);
  else if (e.key === 'ArrowLeft') stepView(-1);
});

/* 7. Idle Preload All Screenshots for 0ms Instant Tab Switching */
function preloadPreviews() {
  const urls = new Set([
    './preview.png',
    './preview-light.png',
    './preview-dag.png',
    './preview-autopilot.png',
    './preview-settings.png',
  ]);
  urls.forEach((u) => {
    const im = new Image();
    im.decoding = 'async';
    im.src = u;
  });
}

/* Init */
setView('overview', false);
requestAnimationFrame(positionThumb);
document.fonts?.ready?.then(positionThumb);
if (typeof ResizeObserver !== 'undefined') {
  new ResizeObserver(positionThumb).observe(switcher);
}
if ('requestIdleCallback' in window) {
  requestIdleCallback(preloadPreviews);
} else {
  setTimeout(preloadPreviews, 500);
}
