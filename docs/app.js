/**
 * macup — Minimal Single-Viewport Splash Micro-Interactions
 * Zero dependencies · Instant image preload · Keyboard-aware Lightbox
 */

const LATEST_RELEASE = '6.3.0';
const VIEW_ORDER = ['overview', 'dag', 'autopilot', 'settings', 'plan'];

const VIEWS = {
  plan: {
    dark: './preview-plan.png?v=6.3.0',
    light: './preview-plan-light.png?v=6.3.0',
    w: 1476,
    h: 1016,
    caption: 'Update plan · Ranked security fixes, review items & rollback notes',
    alt: 'macup v6.3.0 plan output showing a security fix, a major app update to review, and a routine patch',
  },
  overview: {
    dark: './preview.png?v=6.3.0',
    light: './preview-light.png?v=6.3.0',
    w: 1932,
    h: 2272,
    caption: '7-tab report · 5 parallel lanes, triage & system health',
    alt: 'macup overview report showing parallel macOS updates, system health, and 5-lane timeline',
  },
  dag: {
    dark: './preview-dag.png?v=6.3.0',
    light: './preview-dag-light.png?v=6.3.0',
    w: 2276,
    h: 1588,
    caption: 'Live parallel DAG · 5 lanes with split-pane step logs',
    alt: 'macup live 5-lane parallel DAG execution and step log inspector',
  },
  autopilot: {
    dark: './preview-autopilot.png?v=6.3.0',
    light: './preview-autopilot-light.png?v=6.3.0',
    w: 1932,
    h: 1152,
    caption: 'Autopilot Control Plane · 6 macOS guards & clickable macup.app alerts',
    alt: 'macup Autopilot control plane with privacy-prompt-free macOS guards',
  },
  settings: {
    dark: './preview-settings.png?v=6.3.0',
    light: './preview-settings-light.png?v=6.3.0',
    w: 1932,
    h: 1404,
    caption: 'Preferences Studio · 6 WCAG themes auto-calibrated to terminal RGB',
    alt: 'macup Preferences and Theme Studio with 6 adaptive themes',
  },
};

const INSTALL_METHODS = {
  brew: {
    cmd: 'brew install HMarzban/tap/macup',
    note: 'Includes completions',
  },
  aqua: {
    cmd: 'aqua g -i HMarzban/macup',
    note: 'aqua registry',
  },
  mise: {
    cmd: 'mise use -g aqua:HMarzban/macup',
    note: 'Via aqua',
  },
  go: {
    cmd: 'go install github.com/HMarzban/macup/cmd/macup@latest',
    note: 'Go 1.26+ · Unpinned source build',
  },
  source: {
    cmd: 'git clone --depth 1 --branch v6.3.0 https://github.com/HMarzban/macup.git && cd macup && make install',
    note: 'Installs to ~/.local/bin',
  },
};

const PILLAR_ORDER = ['security', 'plan', 'fleet', 'reliability'];

const RELEASE_PILLARS = {
  security: {
    summary: 'Highlights urgent security fixes in Attention and loads Sparkle or GitHub release notes on demand.',
    before: 'Security fixes looked the same as routine updates, and reading changelogs meant leaving the terminal.',
    now: 'Attention surfaces macOS KEVs and high/critical Homebrew CVEs, and pressing n fetches release notes on demand.',
    bullets: [
      { lead: 'Security priority triage:', parts: [' Flags actively exploited macOS issues (Apple SOFA v2) and high or critical Homebrew formula fixes across Attention and ', { code: 'status --json' }, '.'] },
      { lead: 'On-demand release notes:', parts: [' Press ', { code: 'n' }, ' in Changes, Attention, or Apps to read Sparkle or GitHub release notes cached for 24 hours (zero overhead on normal runs).'] },
      { lead: 'Full control:', parts: [' Set ', { code: 'check_security_advisories = false' }, ' to disable advisory lookups; a known update still exits ', { code: '10' }, ' if a feed is unreachable.'] },
    ],
    tryCmd: 'macup check && macup plan',
    docsHref: './docs/#advisories',
    docsLabel: 'Read advisory guide',
  },
  plan: {
    summary: 'Ranks cached updates by urgency and adds non-interactive starter configuration setup.',
    before: 'Picking what to update first meant scanning each tab manually, and first-run setup always prompted interactively.',
    now: 'macup plan orders security fixes, review items, and routine patches with risk, impact, and rollback notes.',
    bullets: [
      { lead: 'Ranked update plan:', parts: [' Run ', { code: 'macup plan' }, ' (or ', { code: '--json' }, ' / ', { code: '--plain' }, ') to inspect priority, risk, impact, and rollback requirements before upgrading.'] },
      { lead: 'Quick setup:', parts: [' Run ', { code: 'macup init --quick' }, ' (or ', { code: '--dry-run' }, ') to create a missing starter config without touching existing settings or schedules.'] },
      { lead: 'Status recommendations:', parts: [' ', { code: 'macup status --json' }, ' keeps schema version 2 and adds ', { code: 'recommendations' }, ', ', { code: 'age_warning' }, ', and security counts.'] },
    ],
    tryCmd: 'macup init --quick --dry-run',
    docsHref: './docs/#plan',
    docsLabel: 'Quick setup & plan',
  },
  fleet: {
    summary: 'Adds an opt-in foreground menu bar view, shared [team] limits, and offline fleet policy reports.',
    before: 'Checking cached status from the menu bar required external bar scripts, and teams had no offline policy summary.',
    now: 'macup menubar shows cached counts with Terminal actions, and macup fleet evaluates local reports offline.',
    bullets: [
      { lead: 'Foreground menu bar:', parts: [' Run ', { code: 'macup menubar' }, ' in a desktop session to read cached status every minute without installing a login item (', { code: '--plain' }, ' / ', { code: '--json' }, ' for one snapshot).'] },
      { lead: 'Shared [team] policy:', parts: [' Set ', { code: 'prefetch_only = true' }, ', ', { code: 'max_check_age_hours' }, ', and ', { code: 'max_security_findings' }, ' in ', { code: 'config.toml' }, ' to cap scheduled work.'] },
      { lead: 'Offline fleet summary:', parts: [' Collect ', { code: 'macup fleet report <alias> --json' }, ' files and pipe them into ', { code: 'macup fleet summary --exit-code' }, ' (zero uploads, omits hostnames and package names).'] },
    ],
    tryCmd: 'macup menubar --plain',
    docsHref: './docs/#fleet',
    docsLabel: 'Menu bar & fleet docs',
  },
  reliability: {
    summary: 'Hardens rollback recovery, shared Homebrew eligibility rules, cache safety, and aqua/mise installation.',
    before: 'Interrupted restores and edge-case Homebrew states could diverge between interactive checks and Autopilot.',
    now: 'Interactive checks, background downloads, and rollbacks share unified eligibility, staged recovery, and strict file checks.',
    bullets: [
      { lead: 'Staged rollback safety:', parts: [' Restores stage app and Homebrew metadata together, check the saved target path, report pin failures, and keep failed backups for retry.'] },
      { lead: 'Unified eligibility & safety:', parts: [' Feed downloads validate destinations (including through HTTP proxies) with size caps, cached files reject links, privacy guards cover macOS firmlinks, and downgrades require manual review.'] },
      { lead: 'More install options:', parts: [' Install directly via ', { code: 'aqua g -i HMarzban/macup' }, ' or ', { code: 'mise use -g aqua:HMarzban/macup' }, ' alongside Homebrew.'] },
    ],
    tryCmd: 'macup rollback --list',
    docsHref: './docs/#rollback',
    docsLabel: 'Rollback & safety guide',
  },
};

const reducedMotion = window.matchMedia?.('(prefers-reduced-motion: reduce)')?.matches ?? false;

let activeView = 'overview';
let activeMethod = 'brew';
let swapTimer = 0;
let notifyHideTimer = 0;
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
const autopilotNotify = document.getElementById('autopilot-notify');
const lightbox = document.getElementById('lightbox');
const lightboxImg = document.getElementById('lightbox-img');
const lightboxCaption = document.getElementById('lightbox-caption');
const lightboxCounter = document.getElementById('lightbox-counter');
const lightboxClose = document.getElementById('lightbox-close');
const lightboxPrev = document.getElementById('lightbox-prev');
const lightboxNext = document.getElementById('lightbox-next');

let suppressStageClickUntil = 0;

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

function updateLightboxCounter() {
  if (!lightboxCounter) return;
  const idx = VIEW_ORDER.indexOf(activeView);
  lightboxCounter.textContent = `${idx + 1} / ${VIEW_ORDER.length}`;
}

/* 2. Silky Preview Crossfade + Synchronized Caption */
function setView(view, animate = true) {
  if (!VIEWS[view]) return;
  activeView = view;
  const spec = VIEWS[view];
  const nextSrc = srcForView(view);

  if (previewFrame) previewFrame.dataset.view = view;
  if (autopilotNotify) {
    const showNotify = view === 'autopilot';
    clearTimeout(notifyHideTimer);
    autopilotNotify.setAttribute('aria-hidden', String(!showNotify));
    autopilotNotify.tabIndex = showNotify ? 0 : -1;
    if (showNotify) {
      autopilotNotify.hidden = false;
      if (reducedMotion || !animate) {
        autopilotNotify.classList.add('is-visible');
      } else {
        requestAnimationFrame(() => autopilotNotify.classList.add('is-visible'));
      }
    } else {
      autopilotNotify.classList.remove('is-visible');
      if (reducedMotion || !animate) {
        autopilotNotify.hidden = true;
      } else {
        notifyHideTimer = setTimeout(() => {
          if (activeView !== 'autopilot') autopilotNotify.hidden = true;
        }, 280);
      }
    }
  }
  switcherBtns.forEach((b) => {
    b.setAttribute('aria-selected', String(b.dataset.view === view));
  });
  positionThumb();
  updateLightboxCounter();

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
    clearTimeout(swapTimer);
    previewImg.classList.remove('is-swapping');
    stageCaption.classList.remove('is-swapping');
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

if (autopilotNotify) {
  autopilotNotify.addEventListener('click', (e) => {
    e.stopPropagation();
    setView('overview', true);
  });
}

/* 3. Install Method Switcher + Scroll Affordance + Morphing Copy Action */
function updateCmdOverflow() {
  if (!installCmdEl) return;
  const maxScroll = installCmdEl.scrollWidth - installCmdEl.clientWidth;
  if (maxScroll <= 2) {
    installCmdEl.dataset.overflow = 'none';
    return;
  }
  const atStart = installCmdEl.scrollLeft <= 2;
  const atEnd = installCmdEl.scrollLeft >= maxScroll - 2;
  if (atStart) installCmdEl.dataset.overflow = 'right';
  else if (atEnd) installCmdEl.dataset.overflow = 'left';
  else installCmdEl.dataset.overflow = 'both';
}

function setInstallMethod(method) {
  if (!INSTALL_METHODS[method]) return;
  activeMethod = method;
  const spec = INSTALL_METHODS[method];
  installCmdEl.textContent = spec.cmd;
  installCmdEl.scrollLeft = 0;
  installNoteEl.textContent = spec.note;
  methodBtns.forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.method === method)));
  copyBtn.classList.remove('is-copied');
  requestAnimationFrame(updateCmdOverflow);
}

methodBtns.forEach((b) => b.addEventListener('click', () => setInstallMethod(b.dataset.method)));
installCmdEl?.addEventListener('scroll', updateCmdOverflow, { passive: true });

async function copyText(text) {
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
}

async function copyInstall() {
  await copyText(INSTALL_METHODS[activeMethod].cmd);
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
  setView(activeView, true);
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

/* 6. Lightbox with Prev / Next, Body Scroll Lock & Touch Swipe Navigation */
function openLightbox() {
  const spec = VIEWS[activeView];
  lightboxImg.src = srcForView(activeView);
  lightboxImg.alt = spec.alt;
  lightboxCaption.textContent = spec.caption;
  updateLightboxCounter();
  lightbox.hidden = false;
  document.body.classList.add('is-lightbox-open');
  lightboxClose.focus();
}

function closeLightbox() {
  lightbox.hidden = true;
  document.body.classList.remove('is-lightbox-open');
  previewFrame.focus();
}

function attachHorizontalSwipe(el, onSwipe) {
  if (!el) return;
  let startX = 0;
  let startY = 0;
  let tracking = false;

  el.addEventListener('touchstart', (e) => {
    if (e.touches.length !== 1) {
      tracking = false;
      return;
    }
    startX = e.touches[0].clientX;
    startY = e.touches[0].clientY;
    tracking = true;
  }, { passive: true });

  el.addEventListener('touchcancel', () => { tracking = false; }, { passive: true });

  el.addEventListener('touchend', (e) => {
    if (!tracking || e.changedTouches.length !== 1) return;
    tracking = false;
    const dx = e.changedTouches[0].clientX - startX;
    const dy = e.changedTouches[0].clientY - startY;
    if (Math.abs(dx) >= 42 && Math.abs(dx) > Math.abs(dy) * 1.25) {
      onSwipe(dx < 0 ? 1 : -1);
    }
  }, { passive: true });
}

attachHorizontalSwipe(previewFrame, (delta) => {
  suppressStageClickUntil = performance.now() + 350;
  stepView(delta);
});

attachHorizontalSwipe(lightbox, (delta) => {
  stepView(delta);
});

previewFrame.addEventListener('click', () => {
  if (performance.now() < suppressStageClickUntil) return;
  openLightbox();
});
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
  if (isReleaseOpen()) {
    if (e.key === 'ArrowRight') {
      e.preventDefault();
      stepPillar(1, document.activeElement?.closest?.('.rel-tabs') != null);
    } else if (e.key === 'ArrowLeft') {
      e.preventDefault();
      stepPillar(-1, document.activeElement?.closest?.('.rel-tabs') != null);
    } else if (e.key === 'Home' && document.activeElement?.closest?.('.rel-tabs')) {
      e.preventDefault();
      setPillar(PILLAR_ORDER[0], true, true);
    } else if (e.key === 'End' && document.activeElement?.closest?.('.rel-tabs')) {
      e.preventDefault();
      setPillar(PILLAR_ORDER[PILLAR_ORDER.length - 1], true, true);
    } else if (e.key >= '1' && e.key <= '4') {
      const target = PILLAR_ORDER[Number(e.key) - 1];
      if (target) {
        e.preventDefault();
        setPillar(target, true, false);
      }
    }
    return;
  }
  if (!lightbox.hidden) {
    if (e.key === 'Escape') { e.preventDefault(); closeLightbox(); }
    else if (e.key === 'ArrowRight') { e.preventDefault(); stepView(1); }
    else if (e.key === 'ArrowLeft') { e.preventDefault(); stepView(-1); }
    return;
  }
  if (e.key === 'ArrowRight') stepView(1);
  else if (e.key === 'ArrowLeft') stepView(-1);
});

/* 6b. Interactive v6.3.0 Release Spotlight & Productivity Impact Dialog */
const releaseDialog = document.getElementById('release-dialog');
const releaseClose = document.getElementById('release-close');
const releaseTriggers = Array.from(document.querySelectorAll('[data-open-release]'));
const relTabsEl = document.getElementById('rel-tabs');
const relTabsThumb = document.getElementById('rel-tabs-thumb');
const relTabBtns = relTabsEl ? Array.from(relTabsEl.querySelectorAll('.rel-tab')) : [];
const relPanel = document.getElementById('rel-panel');
const relSummary = document.getElementById('rel-summary');
const relBefore = document.getElementById('rel-before');
const relNow = document.getElementById('rel-now');
const relList = document.getElementById('rel-list');
const relTryChip = document.getElementById('rel-try-chip');
const relTryCmd = document.getElementById('rel-try-cmd');
const relDocsLink = document.getElementById('rel-docs-link');
const relCopyUpgrade = document.getElementById('rel-copy-upgrade');
const relLive = document.getElementById('rel-live');
const relGrab = document.getElementById('rel-grab');
const relHead = document.getElementById('rel-head');

let activePillar = 'security';
let pillarSwapTimer = 0;
let relTryTimer = 0;
let relUpgradeTimer = 0;
let supportsDisplayTransition;

function isReleaseOpen() {
  return Boolean(releaseDialog && releaseDialog.open);
}

function canTransitionDisplay() {
  if (supportsDisplayTransition !== undefined) return supportsDisplayTransition;
  if (!window.CSS?.supports?.('transition-behavior', 'allow-discrete') || !document.body) {
    return false;
  }
  const probe = document.createElement('div');
  probe.style.cssText = 'transition: display 1s allow-discrete !important; display: block;';
  document.body.appendChild(probe);
  getComputedStyle(probe).display;
  probe.style.display = 'none';
  supportsDisplayTransition = getComputedStyle(probe).display === 'block';
  probe.remove();
  return supportsDisplayTransition;
}

function supportsTopLayerExit() {
  return Boolean(window.CSS?.supports?.('overlay', 'auto') && canTransitionDisplay());
}

async function closeReleaseDialog() {
  if (!releaseDialog || !releaseDialog.open) return;
  if (!reducedMotion && !supportsTopLayerExit()) {
    if (releaseDialog.hasAttribute('data-closing')) return;
    releaseDialog.setAttribute('data-closing', '');
    const anims = releaseDialog.getAnimations ? releaseDialog.getAnimations({ subtree: true }) : [];
    if (anims.length > 0) {
      await Promise.race([
        Promise.allSettled(anims.map((a) => a.finished)),
        new Promise((r) => setTimeout(r, 320)),
      ]);
    }
    if (!releaseDialog.hasAttribute('data-closing')) return;
    releaseDialog.removeAttribute('data-closing');
  }
  releaseDialog.close();
}

function positionRelThumb() {
  if (!relTabsThumb || !relTabsEl) return;
  const btn = relTabBtns.find((b) => b.dataset.pillar === activePillar);
  if (!btn || btn.offsetWidth === 0) return;
  relTabsThumb.style.setProperty('--tx', `${btn.offsetLeft}px`);
  relTabsThumb.style.setProperty('--tw', `${btn.offsetWidth}px`);
}

function createCheckIcon() {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('width', '14');
  svg.setAttribute('height', '14');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('fill', 'none');
  svg.setAttribute('stroke', 'currentColor');
  svg.setAttribute('stroke-width', '2.4');
  svg.setAttribute('stroke-linecap', 'round');
  svg.setAttribute('stroke-linejoin', 'round');
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
  path.setAttribute('d', 'M20 6 9 17l-5-5');
  svg.appendChild(path);
  return svg;
}

function renderPillarContent(pillarKey) {
  const spec = RELEASE_PILLARS[pillarKey] || RELEASE_PILLARS.security;
  if (relSummary) relSummary.textContent = spec.summary;
  if (relBefore) relBefore.textContent = spec.before;
  if (relNow) relNow.textContent = spec.now;
  if (relTryCmd) relTryCmd.textContent = spec.tryCmd;
  if (relTryChip) {
    relTryChip.classList.remove('is-copied');
    relTryChip.setAttribute('aria-label', `Copy command: ${spec.tryCmd}`);
  }
  if (relDocsLink) {
    relDocsLink.href = spec.docsHref;
    const span = relDocsLink.querySelector('span');
    if (span) span.textContent = spec.docsLabel;
  }
  if (relList) {
    relList.textContent = '';
    for (const item of spec.bullets) {
      const li = document.createElement('li');
      li.className = 'rel-item';
      li.appendChild(createCheckIcon());
      const wrap = document.createElement('span');
      const strong = document.createElement('strong');
      strong.textContent = item.lead;
      wrap.appendChild(strong);
      for (const part of item.parts) {
        if (typeof part === 'string') {
          wrap.appendChild(document.createTextNode(part));
        } else if (part && part.code) {
          const code = document.createElement('code');
          code.textContent = part.code;
          wrap.appendChild(code);
        }
      }
      li.appendChild(wrap);
      relList.appendChild(li);
    }
  }
}

function setPillar(pillarKey, animate = true, moveFocus = false) {
  if (!RELEASE_PILLARS[pillarKey]) return;
  activePillar = pillarKey;
  let activeBtn = null;
  relTabBtns.forEach((b) => {
    const selected = b.dataset.pillar === pillarKey;
    b.setAttribute('aria-selected', String(selected));
    b.tabIndex = selected ? 0 : -1;
    if (selected) activeBtn = b;
  });
  if (relPanel && activeBtn) {
    relPanel.setAttribute('aria-labelledby', activeBtn.id);
  }
  if (moveFocus && activeBtn) activeBtn.focus();
  positionRelThumb();

  if (!animate || reducedMotion || !relPanel) {
    clearTimeout(pillarSwapTimer);
    relPanel?.classList.remove('is-swapping');
    renderPillarContent(pillarKey);
    return;
  }
  clearTimeout(pillarSwapTimer);
  relPanel.classList.add('is-swapping');
  pillarSwapTimer = setTimeout(() => {
    renderPillarContent(pillarKey);
    requestAnimationFrame(() => relPanel.classList.remove('is-swapping'));
  }, 100);
}

function stepPillar(delta, moveFocus = false) {
  const idx = PILLAR_ORDER.indexOf(activePillar);
  const next = PILLAR_ORDER[(idx + delta + PILLAR_ORDER.length) % PILLAR_ORDER.length];
  setPillar(next, true, moveFocus);
}

function openReleaseDialog(pillarKey) {
  if (!releaseDialog || releaseDialog.open) return;
  if (lightbox && !lightbox.hidden) closeLightbox();
  releaseDialog.removeAttribute('data-closing');
  root.dataset.releaseSeen = 'true';
  try { localStorage.setItem('macup.seenRelease', LATEST_RELEASE); } catch (_) {}
  if (pillarKey && RELEASE_PILLARS[pillarKey]) {
    setPillar(pillarKey, false, false);
  } else {
    renderPillarContent(activePillar);
  }
  releaseDialog.showModal();
  requestAnimationFrame(positionRelThumb);
}

function announceRel(msg) {
  if (!relLive) return;
  relLive.textContent = '';
  requestAnimationFrame(() => { relLive.textContent = msg; });
}

if (releaseDialog) {
  releaseTriggers.forEach((btn) => {
    btn.addEventListener('click', () => openReleaseDialog());
  });
  releaseClose?.addEventListener('click', () => closeReleaseDialog());
  relTabBtns.forEach((btn) => {
    btn.addEventListener('click', () => {
      if (btn.dataset.pillar !== activePillar) setPillar(btn.dataset.pillar, true, false);
    });
  });

  releaseDialog.addEventListener('cancel', (e) => {
    if (!reducedMotion && !supportsTopLayerExit()) {
      e.preventDefault();
      closeReleaseDialog();
    }
  });

  releaseDialog.addEventListener('close', () => {
    releaseDialog.returnValue = '';
    const url = new URL(window.location.href);
    let changed = false;
    if (url.searchParams.has('whats-new')) {
      url.searchParams.delete('whats-new');
      changed = true;
    }
    if (url.hash === '#whats-new') {
      url.hash = '';
      changed = true;
    }
    if (changed) {
      try { history.replaceState(null, '', url.pathname + url.search + url.hash); } catch (_) {}
    }
  });

  // Safari light-dismiss fallback when native <dialog closedby="any"> is unsupported
  if (!('closedBy' in HTMLDialogElement.prototype)) {
    const isOutside = (e) => {
      const r = releaseDialog.getBoundingClientRect();
      return e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom;
    };
    let pressedOutside = false;
    releaseDialog.addEventListener('pointerdown', (e) => {
      pressedOutside = isOutside(e);
    });
    releaseDialog.addEventListener('pointerup', (e) => {
      if (pressedOutside && isOutside(e)) closeReleaseDialog();
      pressedOutside = false;
    });
  }

  // Horizontal swipe between pillars (skipping touches on scrollable <code>)
  if (relPanel) {
    let sx = 0;
    let sy = 0;
    let tracking = false;
    relPanel.addEventListener('touchstart', (e) => {
      if (e.touches.length !== 1 || e.target?.closest?.('code')) {
        tracking = false;
        return;
      }
      sx = e.touches[0].clientX;
      sy = e.touches[0].clientY;
      tracking = true;
    }, { passive: true });
    relPanel.addEventListener('touchcancel', () => { tracking = false; }, { passive: true });
    relPanel.addEventListener('touchend', (e) => {
      if (!tracking || e.changedTouches.length !== 1) return;
      tracking = false;
      const dx = e.changedTouches[0].clientX - sx;
      const dy = e.changedTouches[0].clientY - sy;
      if (Math.abs(dx) >= 44 && Math.abs(dx) > Math.abs(dy) * 1.3) {
        stepPillar(dx < 0 ? 1 : -1, false);
      }
    }, { passive: true });
  }

  // Mobile sheet swipe-down dismiss on grab handle / header
  for (const dragZone of [relGrab, relHead]) {
    if (!dragZone) continue;
    let startY = 0;
    let startX = 0;
    let dragging = false;
    dragZone.addEventListener('touchstart', (e) => {
      if (e.touches.length !== 1 || e.target?.closest?.('button')) {
        dragging = false;
        return;
      }
      startY = e.touches[0].clientY;
      startX = e.touches[0].clientX;
      dragging = true;
    }, { passive: true });
    dragZone.addEventListener('touchcancel', () => { dragging = false; }, { passive: true });
    dragZone.addEventListener('touchend', (e) => {
      if (!dragging || e.changedTouches.length !== 1) return;
      dragging = false;
      const dy = e.changedTouches[0].clientY - startY;
      const dx = Math.abs(e.changedTouches[0].clientX - startX);
      if (dy > 72 && dy > dx * 1.2) closeReleaseDialog();
    }, { passive: true });
  }

  relTryChip?.addEventListener('click', async () => {
    const cmd = RELEASE_PILLARS[activePillar]?.tryCmd;
    if (!cmd) return;
    await copyText(cmd);
    relTryChip.classList.add('is-copied');
    announceRel(`Copied: ${cmd}`);
    clearTimeout(relTryTimer);
    relTryTimer = setTimeout(() => relTryChip.classList.remove('is-copied'), 1600);
  });

  relCopyUpgrade?.addEventListener('click', async () => {
    const cmd = 'brew upgrade --cask macup';
    await copyText(cmd);
    relCopyUpgrade.classList.add('is-copied');
    announceRel(`Copied: ${cmd}`);
    clearTimeout(relUpgradeTimer);
    relUpgradeTimer = setTimeout(() => relCopyUpgrade.classList.remove('is-copied'), 1600);
  });
}

/* 7. Idle Preload All Screenshots for 0ms Instant Tab & Theme Switching */
function preloadPreviews() {
  const mode = currentMode();
  const altMode = mode === 'light' ? 'dark' : 'light';
  const urls = [
    ...VIEW_ORDER.map((k) => VIEWS[k][mode]),
    ...VIEW_ORDER.map((k) => VIEWS[k][altMode]),
  ];
  new Set(urls).forEach((u) => {
    const im = new Image();
    im.decoding = 'async';
    im.src = u;
  });
}

/* 8. Live GitHub Star Count (auto-hydrates once public; silent on localhost/private) */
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
function syncResponsiveMetrics() {
  positionThumb();
  positionRelThumb();
  updateCmdOverflow();
}

setView('overview', false);
requestAnimationFrame(syncResponsiveMetrics);
document.fonts?.ready?.then(syncResponsiveMetrics);
if (typeof ResizeObserver !== 'undefined') {
  const ro = new ResizeObserver(syncResponsiveMetrics);
  if (switcher) ro.observe(switcher);
  if (relTabsEl) ro.observe(relTabsEl);
  if (installCmdEl) ro.observe(installCmdEl);
}
if (window.location.hash === '#whats-new' || new URLSearchParams(window.location.search).has('whats-new')) {
  requestAnimationFrame(() => openReleaseDialog());
}
window.addEventListener('orientationchange', () => {
  setTimeout(syncResponsiveMetrics, 120);
});
if ('requestIdleCallback' in window) {
  requestIdleCallback(() => {
    preloadPreviews();
    hydrateStarCount();
  });
} else {
  setTimeout(() => {
    preloadPreviews();
    hydrateStarCount();
  }, 500);
}
