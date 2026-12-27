(() => {
  'use strict';

  const $ = (sel, root = document) => root.querySelector(sel);
  const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));

  const ACTIVE_STATES = new Set(['trying', 'downloading', 'cancelling']);
  const RECENT_KEY = 'movie-butler-recent-v1';

  const ICON = {
    download: '<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 4v11"/><path d="M7.5 10.5L12 15l4.5-4.5"/><path d="M5 19h14"/></svg>',
    downloadSmall: '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 4v11"/><path d="M7.5 10.5L12 15l4.5-4.5"/><path d="M5 19h14"/></svg>',
    check: '<svg viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>',
    checkBig: '<svg viewBox="0 0 24 24" width="48" height="48" fill="none" stroke="currentColor" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>',
    alert: '<svg viewBox="0 0 24 24" width="44" height="44" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 4l9 16H3z"/><path d="M12 10v4"/><circle cx="12" cy="17" r=".7" fill="currentColor"/></svg>',
    alertSmall: '<svg viewBox="0 0 24 24" width="21" height="21" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 7.5v5.5"/><circle cx="12" cy="16.5" r=".7" fill="currentColor"/></svg>',
    film: '<svg viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="3"/><path d="M7 5v14M17 5v14M3 9.5h4M17 9.5h4M3 14.5h4M17 14.5h4"/></svg>',
    clock: '<svg viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.2 2"/></svg>',
    arrow: '<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M5 12h14M13 6l6 6-6 6"/></svg>',
    refresh: '<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 11a8 8 0 10-2.3 6.3"/><path d="M20 5v6h-6"/></svg>',
    x: '<svg viewBox="0 0 24 24" width="24" height="24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M9 9l6 6M15 9l-6 6"/></svg>'
  };

  const state = {
    status: null,
    search: null,
    job: null,
    jobs: [],
    follows: [],
    activeView: 'home',
    lastNonJobHash: null,
    recent: [],
    timers: { job: null, jobs: null, follows: null, loadingText: null },
    jobSeq: 0,
    jobsSeq: 0,
    followsSeq: 0,
    searchSeq: 0,
    searchAbort: null,
    pendingSearch: null
  };

  // ---------- small helpers ----------
  function esc(value) {
    return String(value == null ? '' : value).replace(/[&<>"']/g, ch => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[ch]));
  }

  function fmtSize(bytes) {
    const n = Number(bytes) || 0;
    if (n <= 0) return '';
    const units = ['B', 'KB', 'MB', 'GB', 'TB'];
    let v = n, i = 0;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    let s;
    if (i === 0 || v >= 100) s = String(Math.round(v));
    else if (v >= 10) s = v.toFixed(1).replace(/\.0$/, '');
    else s = v.toFixed(2).replace(/\.?0+$/, '');
    return s + ' ' + units[i];
  }

  function fmtSpeed(bps) {
    const n = Number(bps) || 0;
    if (n <= 0) return '';
    return fmtSize(n) + '/s';
  }

  function fmtEta(seconds) {
    const s = Number(seconds) || 0;
    if (!isFinite(s) || s <= 0) return '';
    if (s < 60) return '不到 1 分钟';
    const mins = Math.round(s / 60);
    if (mins < 60) return `约 ${mins} 分钟`;
    const h = Math.floor(mins / 60), m = mins % 60;
    return m > 0 ? `约 ${h} 小时 ${m} 分钟` : `约 ${h} 小时`;
  }

  function parseDate(iso) {
    const d = new Date(iso);
    return isNaN(d.getTime()) ? null : d;
  }

  function fmtTime(iso) {
    const d = parseDate(iso);
    if (!d) return '';
    const now = new Date();
    const pad = n => String(n).padStart(2, '0');
    const hm = `${pad(d.getHours())}:${pad(d.getMinutes())}`;
    const sameDay = (a, b) => a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate();
    if (sameDay(d, now)) return '今天 ' + hm;
    const y = new Date(now); y.setDate(now.getDate() - 1);
    if (sameDay(d, y)) return '昨天 ' + hm;
    if (d.getFullYear() === now.getFullYear()) return `${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
    return `${d.getFullYear()}年${d.getMonth() + 1}月${d.getDate()}日 ${hm}`;
  }

  function fmtFullTime(iso) {
    const d = parseDate(iso);
    if (!d) return '—';
    const pad = n => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
  }

  function sourceLabel(source) {
    return { heima: '黑马磁力', bitsearch: '备用片源 · Bitsearch', nyaa: '备用片源 · Nyaa' }[source] || source || '片源';
  }

  function sourceDotClass(source) {
    if (source === 'heima') return '';
    if (source === 'nyaa') return 'nyaa';
    return 'fallback';
  }

  function matchClass(label) {
    if (label === '高度匹配') return 'match-high';
    if (label === '可能相关') return 'match-mid';
    return 'match-low';
  }

  function allTags(c) {
    const tags = Array.isArray(c.quality) ? c.quality.slice(0, 5) : [];
    if (!tags.length && c.size_bytes) tags.push(fmtSize(c.size_bytes));
    return tags;
  }

  function adminURL(status) {
    if (status && status.admin_url) return status.admin_url;
    const port = (status && status.admin_port) || 2345;
    const proto = location.protocol === 'https:' ? 'http:' : location.protocol;
    return `${proto}//${location.hostname}:${port}/`;
  }

  // ---------- API ----------
  async function api(path, options = {}) {
    const opts = Object.assign({ headers: { Accept: 'application/json' } }, options);
    if (options.body) opts.headers['Content-Type'] = 'application/json';
    let res;
    try {
      res = await fetch(path, opts);
    } catch (err) {
      if (err && err.name === 'AbortError') throw err;
      const e = new Error('连不上服务，请检查家里的网络后再试。');
      e.network = true;
      throw e;
    }
    let data = null;
    try { data = await res.json(); } catch (_) { /* not json */ }
    if (!res.ok) {
      const e = new Error((data && data.error && data.error.message) || '服务暂时不可用，请稍后再试。');
      e.code = data && data.error && data.error.code;
      e.status = res.status;
      throw e;
    }
    return data;
  }

  let toastTimer = null;
  function toast(message) {
    const el = $('#toast');
    if (!el) return;
    el.textContent = message;
    el.hidden = false;
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { el.hidden = true; }, 4200);
  }

  // ---------- recent searches ----------
  function loadRecent() {
    try {
      const raw = JSON.parse(localStorage.getItem(RECENT_KEY) || '[]');
      state.recent = Array.isArray(raw) ? raw.filter(x => typeof x === 'string' && x.trim()).slice(0, 6) : [];
    } catch (_) {
      state.recent = [];
    }
    renderRecent();
  }

  function addRecent(query) {
    const q = query.trim();
    if (!q) return;
    state.recent = [q].concat(state.recent.filter(x => x !== q)).slice(0, 6);
    try { localStorage.setItem(RECENT_KEY, JSON.stringify(state.recent)); } catch (_) { /* private mode */ }
    renderRecent();
  }

  function renderRecent() {
    const wrap = $('#recent-wrap');
    const holder = $('#recent-chips');
    holder.innerHTML = '';
    if (!state.recent.length) { wrap.hidden = true; return; }
    for (const q of state.recent) {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'chip';
      b.dataset.query = q;
      b.textContent = q;
      holder.appendChild(b);
    }
    wrap.hidden = false;
  }

  // ---------- status ----------
  async function refreshStatus() {
    try {
      const st = await api('api/status');
      state.status = st;
    } catch (_) {
      state.status = null;
    }
    applyStatus();
  }

  function applyStatus() {
    const st = state.status;
    const badge = $('#active-badge');
    if (badge) {
      const n = st && Number(st.active_jobs) > 0 ? Number(st.active_jobs) : 0;
      badge.hidden = n === 0;
      badge.textContent = String(n);
    }
    const url = adminURL(st);
    $('#admin-link').href = url;
    const loginLink = $('#login-banner-link');
    loginLink.href = url;

    const banner = $('#login-banner');
    const title = $('#login-banner-title');
    const text = $('#login-banner-text');
    if (!st) {
      banner.hidden = false;
      banner.classList.add('banner-info');
      title.textContent = '下载服务正在启动';
      text.textContent = '服务可能还在准备中，请稍等十几秒后点“刷新状态”。';
      loginLink.hidden = true;
    } else if (!st.xunlei || !st.xunlei.connected) {
      banner.hidden = false;
      banner.classList.add('banner-info');
      title.textContent = '迅雷服务还没准备好';
      text.textContent = '迅雷可能还在启动，请稍等片刻后点“刷新状态”。';
      loginLink.hidden = true;
    } else if (!st.xunlei.logged_in) {
      banner.hidden = false;
      banner.classList.remove('banner-info');
      title.textContent = '迅雷还没有登录';
      text.textContent = '请家里年轻人点右侧按钮登录一次，之后就可以正常下载了。';
      loginLink.hidden = false;
    } else {
      banner.hidden = true;
    }
  }

  function canDownload() {
    const st = state.status;
    return !!(st && st.xunlei && st.xunlei.connected && st.xunlei.logged_in);
  }

  function showLoginNeeded() {
    const banner = $('#login-banner');
    if (banner && !banner.hidden) {
      banner.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
    const st = state.status;
    if (!st || !st.xunlei || !st.xunlei.connected) {
      toast('迅雷服务还没准备好，请稍等片刻再试。');
    } else {
      toast('请先让家里年轻人登录一次迅雷，然后再点下载。');
    }
  }

  // ---------- views & routing ----------
  function clearTimers() {
    if (state.timers.job) { clearTimeout(state.timers.job); state.timers.job = null; }
    if (state.timers.jobs) { clearTimeout(state.timers.jobs); state.timers.jobs = null; }
    if (state.timers.follows) { clearTimeout(state.timers.follows); state.timers.follows = null; }
    state.jobSeq++;
    state.jobsSeq++;
    state.followsSeq++;
  }

  function showView(name) {
    state.activeView = name;
    for (const v of ['home', 'follows', 'job', 'jobs']) {
      const el = $('#view-' + v);
      if (el) el.hidden = v !== name;
    }
    $$('.nav-link').forEach(a => {
      const target = a.dataset.nav === name || (name === 'job' && a.dataset.nav === 'home');
      a.classList.toggle('is-active', target);
      if (target) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
    });
  }

  function route() {
    clearTimers();
    const hash = location.hash || '#/';
    if (hash.startsWith('#/job/')) {
      const id = decodeURIComponent(hash.slice('#/job/'.length).split('?')[0]);
      showView('job');
      const back = $('#job-back');
      const target = state.lastNonJobHash || '#/jobs';
      back.href = target;
      const backLabels = { '#/jobs': ' 返回我的下载', '#/follows': ' 返回追剧清单' };
      back.lastChild.textContent = backLabels[target] || ' 返回找电影';
      window.scrollTo(0, 0);
      loadJob(id);
      return;
    }
    if (hash.startsWith('#/follows')) {
      state.lastNonJobHash = '#/follows';
      showView('follows');
      window.scrollTo(0, 0);
      loadFollows();
      refreshStatus();
      return;
    }
    if (hash.startsWith('#/jobs')) {
      state.lastNonJobHash = '#/jobs';
      showView('jobs');
      window.scrollTo(0, 0);
      loadJobs();
      refreshStatus();
      return;
    }
    state.lastNonJobHash = '#/';
    showView('home');
    window.scrollTo(0, 0);
    if (state.pendingSearch) {
      const q = state.pendingSearch;
      state.pendingSearch = null;
      $('#search-input').value = q;
      toggleClearButton();
      runSearch(q);
    }
  }

  // ---------- search ----------
  const LOADING_TEXTS = [
    '同时搜索几个片源，通常只要几秒钟。',
    '正在对比片名，避免找到不对的版本…',
    '还在查找，片源网站有时候会慢一点…'
  ];
  let loadingTextTimer = null;
  let loadingTextIndex = 0;

  function startLoading() {
    $('#search-empty').hidden = true;
    $('#search-results').hidden = true;
    $('#search-loading').hidden = false;
    loadingTextIndex = 0;
    $('#search-loading-text').textContent = LOADING_TEXTS[0];
    if (loadingTextTimer) clearInterval(loadingTextTimer);
    loadingTextTimer = setInterval(() => {
      loadingTextIndex = (loadingTextIndex + 1) % LOADING_TEXTS.length;
      $('#search-loading-text').textContent = LOADING_TEXTS[loadingTextIndex];
    }, 2800);
  }

  function stopLoading() {
    $('#search-loading').hidden = true;
    if (loadingTextTimer) { clearInterval(loadingTextTimer); loadingTextTimer = null; }
  }

  function toggleClearButton() {
    $('#search-clear').hidden = !$('#search-input').value.trim();
  }

  function showEmpty(title, text, retry = true) {
    $('#search-results').hidden = true;
    const followBtn = $('#results-follow');
    if (followBtn) followBtn.hidden = true;
    $('#search-empty').hidden = false;
    $('#empty-title').textContent = title;
    $('#empty-text').textContent = text;
    $('#empty-retry').hidden = !retry;
  }

  async function runSearch(raw) {
    const q = String(raw || '').trim().replace(/\s+/g, ' ');
    if (!q) {
      $('#search-input').focus();
      toast('请先输入电影名字。');
      return;
    }
    $('#search-input').value = q;
    toggleClearButton();
    addRecent(q);

    if (state.searchAbort) state.searchAbort.abort();
    const controller = new AbortController();
    state.searchAbort = controller;
    const seq = ++state.searchSeq;

    startLoading();
    try {
      const resp = await api('api/search?q=' + encodeURIComponent(q), { signal: controller.signal });
      if (seq !== state.searchSeq) return;
      state.search = resp;
      stopLoading();
      renderSearch(resp);
    } catch (err) {
      if (err && err.name === 'AbortError') return;
      if (seq !== state.searchSeq) return;
      state.search = null;
      stopLoading();
      showEmpty('搜索没有成功', (err && err.message) || '片源网站暂时连不上，请稍后再试。', true);
    }
  }

  function renderSearch(resp) {
    const cands = Array.isArray(resp.candidates) ? resp.candidates : [];
    const query = resp.query || '';
    if (!cands.length) {
      showEmpty(`没有找到《${query}》相关的版本`, resp.notice || '换个片名再试试，比如只输入电影名字，不要带“高清”“下载”这些字。', true);
      return;
    }
    $('#search-empty').hidden = true;
    $('#results-kicker').textContent = '搜索结果';
    $('#results-title').textContent = `《${query}》的搜索结果`;
    $('#results-count').textContent = `共 ${cands.length} 个版本`;
    const followBtn = $('#results-follow');
    if (followBtn) {
      followBtn.hidden = false;
      followBtn.disabled = false;
      followBtn.dataset.followQuery = query;
    }

    const notice = $('#results-notice');
    if (resp.notice) {
      notice.hidden = false;
      notice.innerHTML = `${ICON.alertSmall}<span>${esc(resp.notice)}</span>`;
    } else {
      notice.hidden = true;
      notice.innerHTML = '';
    }

    const byId = new Map(cands.map(c => [c.id, c]));
    const recIds = Array.isArray(resp.recommended) ? resp.recommended : [];
    let top = null;
    for (const id of recIds) { if (byId.has(id)) { top = byId.get(id); break; } }
    if (!top) top = cands.find(c => c.accurate) || null;

    const pickSlot = $('#pick-slot');
    if (top) {
      pickSlot.innerHTML = pickCardHTML(top, query);
    } else {
      pickSlot.innerHTML = `<div class="no-pick">${ICON.alertSmall}<div><h3>没有找到和《${esc(query)}》高度匹配的版本</h3><p>片名可能和片源里的写法不一样。可以只输入电影名字，或者换个常见的译名再搜一次。下面的结果请核对片名后再选。</p></div></div>`;
    }

    const accurate = cands.filter(c => c.accurate && (!top || c.id !== top.id));
    const accurateSlot = $('#accurate-slot');
    if (accurate.length) {
      accurateSlot.innerHTML = `
        <div class="section-head"><h3>${top ? '其他可以下载的版本' : '可以下载的版本'}</h3><span>${accurate.length} 个</span></div>
        <div class="alt-grid">${accurate.map(c => altCardHTML(c, false)).join('')}</div>`;
    } else {
      accurateSlot.innerHTML = '';
    }

    const low = cands.filter(c => !c.accurate);
    const lowSlot = $('#low-slot');
    if (low.length) {
      const open = top ? '' : ' open';
      const summary = top
        ? `还有 ${low.length} 个可能不太匹配的结果`
        : `找到 ${low.length} 个可能相关的版本，请核对片名`;
      lowSlot.innerHTML = `
        <details class="low-wrap"${open}>
          <summary>${esc(summary)}</summary>
          <p class="low-hint">这些结果的片名和《${esc(query)}》不完全一致，可能不是同一部电影。给老人用的话，建议尽量选上面的版本；确实找不到时，请核对片名后再点下载。</p>
          <div class="alt-grid">${low.map(c => altCardHTML(c, true)).join('')}</div>
        </details>`;
    } else {
      lowSlot.innerHTML = '';
    }

    $('#search-results').hidden = false;
    const head = $('.results-head', $('#search-results'));
    if (head) head.scrollIntoView({ behavior: 'smooth', block: 'start' });
  }

  function tagsHTML(c, cls) {
    const tags = allTags(c);
    if (!tags.length) return '';
    return tags.map(t => `<span class="${cls}">${esc(t)}</span>`).join('');
  }

  function pickCardHTML(c, query) {
    const tags = tagsHTML(c, 'tag');
    const on = Array.isArray(c.also_on) && c.also_on.length ? `<span>也在 <strong>${esc(c.also_on.join('、'))}</strong></span>` : '';
    const published = c.published ? `<span>收录 <strong>${esc(c.published)}</strong></span>` : '';
    return `
      <article class="pick-card">
        <div class="pick-inner">
          <div class="pick-flags">
            <span class="pick-badge">最合适</span>
            <span class="match-badge ${matchClass(c.match_label)}">${esc(c.match_label || '')}</span>
          </div>
          <h3 class="pick-title">${esc(c.title)}</h3>
          ${tags ? `<div class="pick-tags">${tags}</div>` : ''}
          <div class="pick-meta">
            <span>来自 <strong>${esc(c.source_label || sourceLabel(c.source))}</strong></span>
            ${published}
            ${on}
          </div>
          <div class="pick-actions">
            <button type="button" class="btn btn-primary btn-huge" data-download="${esc(c.id)}">${ICON.download}<span>立即下载这个版本</span></button>
            <p class="pick-hint">点一下就会自动下载。<br>如果下载不动或太慢，小管家会自动换别的版本。</p>
          </div>
        </div>
      </article>`;
  }

  function altCardHTML(c, isLow) {
    const tags = tagsHTML(c, 'tag tag-light');
    const metaParts = [];
    if (c.published) metaParts.push('收录 ' + c.published);
    if (Array.isArray(c.also_on) && c.also_on.length) metaParts.push('也在 ' + c.also_on.join('、'));
    if (!metaParts.length && c.size_bytes) metaParts.push(fmtSize(c.size_bytes));
    return `
      <article class="alt-card${isLow ? ' is-low' : ''}">
        <div class="alt-top">
          <span class="alt-source"><span class="source-dot ${sourceDotClass(c.source)}"></span>${esc(c.source_label || sourceLabel(c.source))}</span>
          <span class="match-badge ${matchClass(c.match_label)}">${esc(c.match_label || '')}</span>
        </div>
        <h4 class="alt-title">${esc(c.title)}</h4>
        ${tags ? `<div class="alt-tags">${tags}</div>` : ''}
        <div class="alt-foot">
          <span class="alt-meta">${esc(metaParts.join(' · '))}</span>
          <button type="button" class="btn btn-primary btn-small" data-download="${esc(c.id)}">${ICON.downloadSmall}<span>下载这个</span></button>
        </div>
      </article>`;
  }

  // ---------- download click ----------
  async function handleDownloadClick(btn) {
    if (!state.search) { toast('请先搜索电影。'); return; }
    if (btn.classList.contains('is-busy')) return;
    const id = btn.dataset.download || '';
    const auto = btn.dataset.auto === '1' || id === 'auto' || id === '';
    btn.classList.add('is-busy');
    btn.disabled = true;
    try {
      await refreshStatus();
      if (!canDownload()) { showLoginNeeded(); return; }
      const job = await api('api/jobs', {
        method: 'POST',
        body: JSON.stringify({ search_id: state.search.search_id, candidate_id: auto ? '' : id, auto })
      });
      location.hash = '#/job/' + encodeURIComponent(job.id);
    } catch (err) {
      if (err && err.code === 'search_expired') {
        toast('搜索结果过期了，正在重新搜索…');
        runSearch(state.search.query);
      } else {
        toast((err && err.message) || '开始下载失败，请稍后再试。');
      }
    } finally {
      btn.classList.remove('is-busy');
      btn.disabled = false;
    }
  }

  // ---------- job detail ----------
  async function loadJob(id) {
    const seq = ++state.jobSeq;
    if (!id) { toast('找不到这个下载任务。'); location.hash = '#/jobs'; return; }
    try {
      const job = await api('api/jobs/' + encodeURIComponent(id));
      if (seq !== state.jobSeq || state.activeView !== 'job') return;
      state.job = job;
      renderJob(job);
      if (ACTIVE_STATES.has(job.state)) {
        state.timers.job = setTimeout(() => { if (seq === state.jobSeq) loadJob(id); }, 1500);
      } else {
        refreshStatus();
      }
    } catch (err) {
      if (seq !== state.jobSeq) return;
      if (err && err.status === 404) {
        toast('这个下载记录找不到了。');
        location.hash = '#/jobs';
        return;
      }
      toast((err && err.message) || '读取下载状态失败，正在重试…');
      state.timers.job = setTimeout(() => { if (seq === state.jobSeq) loadJob(id); }, 3000);
    }
  }

  function stepHTML(label, cls) {
    return `<div class="step ${cls}"><span class="step-dot"></span><span>${esc(label)}</span></div>`;
  }

  function jobStageHTML(job) {
    const id = esc(job.id || '');
    const query = job.query || '';
    const attempts = Array.isArray(job.attempts) ? job.attempts : [];
    const total = Number(job.attempt_total) || attempts.length || 1;
    const cur = Math.min(Math.max(Number(job.current_attempt) || attempts.length || 1, 1), total);

    if (job.state === 'trying' || job.state === 'cancelling') {
      const cancelling = job.state === 'cancelling' || job.cancel_requested;
      const latest = attempts[attempts.length - 1] || null;
      const phase = latest ? latest.status : 'resolving';
      const ended = attempts.filter(a => a.ended_at && a.status !== 'ok' && a.status !== 'pending');
      const step1 = (cur === 1 && (phase === 'resolving' || phase === 'creating')) ? 'is-active' : 'is-done';
      const step2 = phase === 'testing' ? 'is-active' : (cur > 1 || ['testing', 'too_slow', 'no_speed', 'timeout', 'task_error', 'task_lost', 'poll_failed'].includes(phase) ? 'is-done' : '');
      const step3 = '';
      const tried = ended.length ? `<ul class="tried-list">${ended.map(a => `<li><strong>${esc(a.source_label || sourceLabel(a.source))}</strong><span>${esc(a.status_text || '没成功')}</span><span class="tried-bad">· ${esc(a.title || '')}</span></li>`).join('')}</ul>` : '';
      const lead = cancelling ? '正在取消这次下载，请稍等…' : `正在试第 ${cur} 个版本（共 ${total} 个）${latest && latest.status_text ? ' · ' + esc(latest.status_text) : ''}`;
      return `
        <div class="stage-card">
          <div class="trying-layout">
            <div class="trying-art"><div class="reel" aria-hidden="true"><span></span><span></span><span></span><span></span></div></div>
            <div>
              <p class="eyebrow">${cancelling ? '正在取消' : '自动找片源'}</p>
              <h2 id="job-heading">${cancelling ? '正在取消下载…' : '正在寻找能下载的版本'}</h2>
              <p class="stage-lead">${lead}</p>
              <p class="stage-sub">${cancelling ? '马上就好。' : '不用操作，通常几十秒就好。如果这个版本太慢或没速度，会自动换下一个。'}</p>
              <div class="steps" aria-label="进度">
                ${stepHTML('找片源', step1)}
                <span class="step-line"></span>
                ${stepHTML('测速度', step2)}
                <span class="step-line"></span>
                ${stepHTML('开始下载', step3)}
              </div>
              ${tried}
              ${cancelling ? '' : `<div class="stage-actions"><button type="button" class="cancel-quiet" data-cancel-job="${id}">取消这次下载</button></div>`}
            </div>
          </div>
        </div>`;
    }

    if (job.state === 'downloading') {
      const pct = Math.max(0, Math.min(100, Number(job.progress) || 0));
      const pctInt = Math.floor(pct + 0.0001);
      const speed = Number(job.speed_bytes_per_second) || 0;
      const size = Number(job.size_bytes) || 0;
      const done = Number(job.downloaded_bytes) || 0;
      const remaining = Math.max(size - done, 0);
      const eta = speed > 0 && remaining > 0 ? remaining / speed : 0;
      const speedText = speed > 0 ? fmtSpeed(speed) : '正在连接…';
      const etaText = eta > 0 ? fmtEta(eta) : (speed > 0 ? '计算中…' : '等待速度');
      const doneText = (fmtSize(done) || '0 MB') + (size > 0 ? `<small>/ ${esc(fmtSize(size))}</small>` : '');
      const source = (job.candidate && (job.candidate.source_label || sourceLabel(job.candidate.source))) || '—';
      const fileLine = job.file_name ? `<p class="file-line">${esc(job.file_name)}</p>` : '';
      const tags = job.candidate ? allTags(job.candidate) : [];
      return `
        <div class="stage-card">
          <div class="download-head">
            <div>
              <p class="eyebrow">正在下载</p>
              <h2 id="job-heading">正在下载《${esc(query)}》</h2>
              ${fileLine}
              ${tags.length ? `<div class="pill-line">${tags.map(t => `<span class="pill">${esc(t)}</span>`).join('')}</div>` : ''}
            </div>
            <div class="download-pct">${pctInt}<small>%</small></div>
          </div>
          <div class="progress" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow="${pctInt}" aria-label="下载进度"><div class="progress-bar" style="width:${pct.toFixed(1)}%"></div></div>
          <div class="stats">
            <div class="stat"><span>下载速度</span><strong>${esc(speedText)}</strong></div>
            <div class="stat"><span>已下载</span><strong>${doneText}</strong></div>
            <div class="stat"><span>预计还要</span><strong>${esc(etaText)}</strong></div>
            <div class="stat"><span>当前片源</span><strong>${esc(source)}</strong></div>
          </div>
          <div class="calm-note">${ICON.check}<span>已经找到速度不错的版本。现在可以放心关掉这个页面，下载会继续；过一会儿去“我的下载”看看就行。</span></div>
          <div class="stage-actions">
            <a class="btn btn-soft" href="#/jobs">查看我的下载</a>
            <button type="button" class="cancel-quiet" data-cancel-job="${id}">取消这次下载</button>
          </div>
        </div>`;
    }

    if (job.state === 'complete') {
      const chip = job.file_name ? `<div class="file-chip">${esc(job.file_name)}</div>` : '';
      return `
        <div class="stage-card is-complete">
          <div class="stage-center">
            <div class="done-art">${ICON.checkBig}</div>
            <p class="eyebrow">下载完成</p>
            <h2 id="job-heading">下载好了！</h2>
            <p class="stage-lead">《${esc(query)}》已经保存到 NAS 的默认下载文件夹。</p>
            ${chip}
            <p class="stage-sub">现在可以打开家里的播放器看啦。</p>
            <div class="center-actions">
              <a class="btn btn-primary" href="#/">再找一部</a>
              <a class="btn btn-soft" href="#/jobs">查看我的下载</a>
            </div>
          </div>
        </div>`;
    }

    if (job.state === 'cancelled') {
      return `
        <div class="stage-card is-failed">
          <div class="stage-center">
            <div class="fail-art">${ICON.x}</div>
            <p class="eyebrow">已取消</p>
            <h2 id="job-heading">已取消下载</h2>
            <p class="stage-lead">《${esc(query)}》这次不下载了，临时文件也已经清理。</p>
            <p class="stage-sub">想看的时候，随时可以重新搜索下载。</p>
            <div class="center-actions">
              <button type="button" class="btn btn-primary" data-research="${esc(query)}">重新搜索这部</button>
              <a class="btn btn-soft" href="#/">再找一部</a>
            </div>
          </div>
        </div>`;
    }

    // failed (and any unknown terminal state)
    const summary = job.error_detail ? `<p class="stage-sub">${esc(job.error_detail)}</p>` : '';
    return `
      <div class="stage-card is-failed">
        <div class="stage-center">
          <div class="fail-art">${ICON.alert}</div>
          <p class="eyebrow">这次没成功</p>
          <h2 id="job-heading">这次没能下载成功</h2>
          <p class="stage-lead">${esc(job.error || '试了几个版本都没有找到足够快的片源。')}</p>
          ${summary}
          <p class="stage-sub">可能是片源太旧，或者网络暂时不稳定。换个片名再试一次，通常就能找到。</p>
          <div class="center-actions">
            <button type="button" class="btn btn-primary" data-research="${esc(query)}">重新搜索这部</button>
            <a class="btn btn-soft" href="#/jobs">查看我的下载</a>
          </div>
        </div>
      </div>`;
  }

  function jobAdminHTML(job) {
    const attempts = Array.isArray(job.attempts) ? job.attempts : [];
    const rows = attempts.map(a => {
      const cls = a.status === 'ok' ? 'ok' : (a.ended_at ? 'bad' : '');
      const extra = [];
      if (a.message) extra.push(esc(a.message));
      if (a.speed_bytes_per_second) extra.push('速度 ' + esc(fmtSpeed(a.speed_bytes_per_second)));
      if (a.task_id) extra.push('任务 ' + esc(a.task_id));
      return `<li><b>#${esc(a.index)} ${esc(a.source_label || sourceLabel(a.source))}</b> · <span class="${cls}">${esc(a.status_text || a.status || '')}</span>${extra.length ? ' · ' + extra.join(' · ') : ''}<br>${esc(a.title || '')}</li>`;
    }).join('');
    return `
      <details class="admin-details">
        <summary>技术信息（给管理员）</summary>
        <table class="admin-table">
          <tr><th>任务编号</th><td>${esc(job.id)}</td></tr>
          <tr><th>迅雷任务</th><td>${esc(job.task_id || '—')}</td></tr>
          <tr><th>搜索词</th><td>${esc(job.query)}</td></tr>
          <tr><th>创建时间</th><td>${esc(fmtFullTime(job.created_at))}</td></tr>
          ${job.error_detail ? `<tr><th>失败原因</th><td>${esc(job.error_detail)}</td></tr>` : ''}
        </table>
        ${rows ? `<ul class="attempt-log">${rows}</ul>` : ''}
      </details>`;
  }

  function renderJob(job) {
    // Polling re-renders this block every 1.5s while a job is active. Keep the
    // "技术信息（给管理员）" <details> open instead of collapsing it on refresh.
    const currentAdmin = $('#job-admin details.admin-details');
    const adminOpen = !!(currentAdmin && currentAdmin.open);
    $('#job-stage').innerHTML = jobStageHTML(job);
    $('#job-admin').innerHTML = jobAdminHTML(job);
    if (adminOpen) {
      const nextAdmin = $('#job-admin details.admin-details');
      if (nextAdmin) nextAdmin.open = true;
    }
  }

  // ---------- jobs list ----------
  async function loadJobs() {
    const seq = ++state.jobsSeq;
    try {
      const data = await api('api/jobs');
      if (seq !== state.jobsSeq || state.activeView !== 'jobs') return;
      state.jobs = Array.isArray(data.jobs) ? data.jobs : [];
      renderJobs();
      const active = state.jobs.filter(j => ACTIVE_STATES.has(j.state));
      if (active.length) {
        state.timers.jobs = setTimeout(() => { if (seq === state.jobsSeq) loadJobs(); }, 2500);
      }
    } catch (err) {
      if (seq !== state.jobsSeq || state.activeView !== 'jobs') return;
      $('#jobs-list').innerHTML = `<div class="panel empty-panel"><h2>暂时读不到下载记录</h2><p>${esc((err && err.message) || '请稍后再试。')}</p></div>`;
      $('#jobs-empty').hidden = true;
      state.timers.jobs = setTimeout(() => { if (seq === state.jobsSeq) loadJobs(); }, 5000);
    }
  }

  function jobIcon(job) {
    if (job.state === 'complete') return ICON.check;
    if (job.state === 'failed') return ICON.alertSmall;
    if (job.state === 'cancelled') return ICON.x;
    if (job.state === 'downloading') return ICON.download;
    return ICON.film;
  }

  function jobRowHTML(job) {
    const id = esc(job.id);
    const query = job.query || '';
    const stateName = job.state || 'failed';
    const stateTexts = {
      trying: '正在找片源', downloading: '正在下载', complete: '下载完成',
      failed: '没有成功', cancelling: '正在取消', cancelled: '已取消'
    };
    const stateText = job.state_text || stateTexts[stateName] || stateName;
    let sub = '';
    let progress = '';
    if (stateName === 'downloading') {
      const pct = Math.max(0, Math.min(100, Number(job.progress) || 0));
      const speed = Number(job.speed_bytes_per_second) || 0;
      const done = fmtSize(job.downloaded_bytes) || '0 MB';
      const size = fmtSize(job.size_bytes);
      sub = `${done}${size ? ' / ' + size : ''} · ${speed > 0 ? fmtSpeed(speed) : '正在连接…'} · ${Math.floor(pct)}%`;
      progress = `<div class="job-progress"><span style="width:${pct.toFixed(1)}%"></span></div>`;
    } else if (stateName === 'trying') {
      const total = Number(job.attempt_total) || (job.attempts && job.attempts.length) || 1;
      const cur = Math.min(Math.max(Number(job.current_attempt) || 1, 1), total);
      sub = `正在试第 ${cur} 个版本（共 ${total} 个）`;
    } else if (stateName === 'complete') {
      sub = job.file_name ? '已保存：' + job.file_name : '已保存到 NAS 的默认下载文件夹';
    } else if (stateName === 'failed') {
      sub = job.error || '没有找到能下载的版本';
    } else if (stateName === 'cancelling') {
      sub = '正在清理临时文件…';
    } else if (stateName === 'cancelled') {
      sub = '这次下载已取消';
    }
    return `
      <a class="job-row" href="#/job/${encodeURIComponent(job.id)}" aria-label="查看《${esc(query)}》的下载详情">
        <div class="job-icon">${jobIcon(job)}</div>
        <div class="job-main">
          <div class="job-title-line">
            <h3 class="job-query">${esc(query)}</h3>
            <span class="job-state state-${esc(stateName)}">${esc(stateText)}</span>
          </div>
          <p class="job-sub">${esc(sub)}</p>
          ${progress}
        </div>
        <div class="job-side">
          <span class="job-time">${esc(fmtTime(job.created_at))}</span>
          <span class="job-arrow">查看 ›</span>
        </div>
      </a>`;
  }

  function renderJobs() {
    const jobs = state.jobs.slice();
    const active = jobs.filter(j => ACTIVE_STATES.has(j.state));
    const finished = jobs.filter(j => !ACTIVE_STATES.has(j.state));
    const sorted = active.concat(finished);
    const list = $('#jobs-list');
    const empty = $('#jobs-empty');
    if (!sorted.length) {
      list.innerHTML = '';
      empty.hidden = false;
      return;
    }
    empty.hidden = true;
    list.innerHTML = sorted.map(jobRowHTML).join('');
  }

  // ---------- manual follow list (TV series) ----------
  // Nothing here runs on a timer. Searching sources and downloading an
  // episode happen only after the user clicks the corresponding button.

  function followBadge(f) {
    if (f.downloading_count > 0) {
      if (f.active_job_state === 'trying') return { text: '正在找片源', cls: 'fb-active' };
      return { text: '正在下载', cls: 'fb-active' };
    }
    if (f.available_count > 0) return { text: `有 ${f.available_count} 集可下载`, cls: 'fb-good' };
    if (f.downloaded_count > 0 && f.last_status !== 'no_episodes' && f.last_status !== 'source_error') {
      return { text: `已下载 ${f.downloaded_count} 集`, cls: 'fb-good' };
    }
    switch (f.last_status) {
      case 'found': return { text: '已找到剧集', cls: 'fb-good' };
      case 'no_episodes': return { text: '没找到新集', cls: 'fb-warn' };
      case 'source_error': return { text: '搜索失败', cls: 'fb-warn' };
      case 'new': return { text: '还没查找', cls: 'fb-muted' };
      default:
        if (f.downloaded_count > 0) return { text: `已下载 ${f.downloaded_count} 集`, cls: 'fb-good' };
        return { text: '在清单里', cls: 'fb-muted' };
    }
  }

  function episodeActionHTML(f, e) {
    const id = esc(f.id);
    const key = esc(e.key);
    if (e.state === 'queued') {
      if (e.job_id) {
        return `<a class="btn btn-soft btn-small" href="#/job/${esc(e.job_id)}">下载中 · 查看</a>`;
      }
      return '<span class="episode-state fb-active">下载中</span>';
    }
    if (e.state === 'downloaded') {
      return '<span class="episode-state ep-done">已下载</span>';
    }
    if (e.state === 'failed') {
      return `<button type="button" class="btn btn-soft btn-small" data-follow-download="${id}" data-episode-key="${key}">重新下载</button>`;
    }
    if (e.state === 'skipped') {
      return `<button type="button" class="btn btn-soft btn-small" data-follow-download="${id}" data-episode-key="${key}">重新下载</button>`;
    }
    const label = e.label || '';
    const actionText = label.includes('合集') || label.includes('全集') ? '下载合集' : '下载这一集';
    return `<button type="button" class="btn btn-primary btn-small" data-follow-download="${id}" data-episode-key="${key}">${actionText}</button>`;
  }

  function followEpisodeHTML(f, e) {
    const tags = (Array.isArray(e.quality) ? e.quality : []).slice(0, 4).map(t => `<span class="tag tag-light">${esc(t)}</span>`).join('');
    return `
      <div class="episode-row">
        <div class="episode-info">
          <span class="episode-label">${esc(e.label || e.key)}</span>
          <div class="episode-title">${esc(e.title || '')}</div>
          ${tags ? `<div class="alt-tags">${tags}</div>` : ''}
        </div>
        <div class="episode-action">${episodeActionHTML(f, e)}</div>
      </div>`;
  }

  function followHistoryHTML(f) {
    const items = Array.isArray(f.history) ? f.history : [];
    if (!items.length) return '';
    const chips = items.map(h => {
      let cls = 'ep-history-item';
      if (h.state === 'downloaded') cls += ' is-done';
      else if (h.state === 'queued') cls += ' is-active';
      else if (h.state === 'failed' || h.state === 'skipped') cls += ' is-bad';
      return `<span class="${cls}">${esc(h.label || h.key)}<small>${esc(h.state_label || '')}</small></span>`;
    }).join('');
    return `<div class="ep-history"><span class="ep-history-title">下载记录</span>${chips}</div>`;
  }

  function followCardHTML(f) {
    const badge = followBadge(f);
    const episodes = Array.isArray(f.episodes) ? f.episodes : [];
    const checked = f.last_search_at ? `上次查找 ${fmtTime(f.last_search_at)}` : '还没查找过';
    const hint = !episodes.length
      ? `<p class="episode-empty">${f.has_searched ? '这次查找没有可下载的剧集。可以再点“查找新集”重试。' : '还没查找过。点“查找新集”才会去片源网站搜索，小管家不会自动搜索或自动下载。'}</p>`
      : '';
    const downloadBtnText = f.last_search_at ? '重新查找新集' : '查找新集';
    return `
      <article class="follow-card${f.downloading_count > 0 ? ' is-downloading' : ''}">
        <div class="follow-top">
          <h3 class="follow-name">${esc(f.name)}</h3>
          <span class="follow-badge ${badge.cls}">${esc(badge.text)}</span>
        </div>
        <p class="follow-meta">
          <span>已下载 <b>${Number(f.downloaded_count) || 0}</b> 集</span>
          ${f.downloading_count > 0 ? `<span>下载中 <b>${Number(f.downloading_count)}</b> 集</span>` : ''}
          <span>${esc(checked)}</span>
        </p>
        ${f.last_message ? `<p class="follow-message">${esc(f.last_message)}</p>` : ''}
        ${episodes.length ? `<div class="episode-list">${episodes.map(e => followEpisodeHTML(f, e)).join('')}</div>` : hint}
        ${followHistoryHTML(f)}
        <div class="follow-actions">
          <button type="button" class="btn btn-primary btn-small" data-follow-search="${esc(f.id)}">${esc(downloadBtnText)}</button>
          <button type="button" class="btn btn-soft btn-small follow-danger" data-follow-remove="${esc(f.id)}" data-name="${esc(f.name)}">不再追了</button>
        </div>
      </article>`;
  }

  function renderFollows() {
    const list = $('#follow-list');
    const empty = $('#follows-empty');
    if (!state.follows.length) {
      list.innerHTML = '';
      empty.hidden = false;
      return;
    }
    empty.hidden = true;
    list.innerHTML = state.follows.map(followCardHTML).join('');
  }

  function replaceFollow(view) {
    if (!view || !view.id) return;
    const idx = state.follows.findIndex(f => f.id === view.id);
    if (idx >= 0) state.follows[idx] = view; else state.follows.unshift(view);
    renderFollows();
  }

  async function loadFollows() {
    const seq = ++state.followsSeq;
    try {
      const data = await api('api/follows');
      if (seq !== state.followsSeq || state.activeView !== 'follows') return;
      state.follows = Array.isArray(data.follows) ? data.follows : [];
      renderFollows();
      // Passive status refresh only while a manual download is active. This
      // GET never searches sources or starts downloads.
      if (state.follows.some(f => Number(f.downloading_count) > 0)) {
        state.timers.follows = setTimeout(() => { if (seq === state.followsSeq) loadFollows(); }, 2500);
      }
    } catch (err) {
      if (seq !== state.followsSeq || state.activeView !== 'follows') return;
      $('#follow-list').innerHTML = `<div class="panel empty-panel"><h2>暂时读不到追剧清单</h2><p>${esc((err && err.message) || '请稍后再试。')}</p></div>`;
      $('#follows-empty').hidden = true;
      state.timers.follows = setTimeout(() => { if (seq === state.followsSeq) loadFollows(); }, 5000);
    }
  }

  async function followFromSearch(btn) {
    if (!state.search) return;
    if (btn.disabled) return;
    btn.disabled = true;
    try {
      await api('api/follows', { method: 'POST', body: JSON.stringify({ name: state.search.query }) });
      toast(`《${state.search.query}》已加入追剧清单。点“查找新集”才会去搜索。`);
      location.hash = '#/follows';
    } catch (err) {
      if (err && err.code === 'follow_exists') {
        toast(err.message || '已经在追剧清单里了。');
        location.hash = '#/follows';
      } else {
        toast((err && err.message) || '加入追剧清单失败，请稍后再试。');
      }
    } finally {
      btn.disabled = false;
    }
  }

  async function submitFollowForm(e) {
    e.preventDefault();
    const input = $('#follow-input');
    const q = input.value.trim();
    if (!q) {
      input.focus();
      toast('请先输入电视剧名字。');
      return;
    }
    const btn = $('#follow-submit');
    if (btn.disabled) return;
    btn.disabled = true;
    btn.textContent = '正在加入…';
    try {
      await api('api/follows', { method: 'POST', body: JSON.stringify({ name: q }) });
      input.value = '';
      toast(`《${q}》已加入追剧清单。点“查找新集”才会去搜索。`);
      loadFollows();
    } catch (err) {
      toast((err && err.message) || '加入追剧清单失败，请稍后再试。');
      if (err && err.code === 'follow_exists') loadFollows();
    } finally {
      btn.disabled = false;
      btn.textContent = '加入清单';
    }
  }

  async function searchFollowEpisodes(btn) {
    if (btn.disabled) return;
    const id = btn.dataset.followSearch || '';
    if (!id) return;
    const oldText = btn.textContent;
    btn.disabled = true;
    btn.textContent = '正在查找…';
    try {
      const view = await api('api/follows/' + encodeURIComponent(id) + '/search', { method: 'POST' });
      replaceFollow(view);
      if (view.last_status === 'found') {
        toast(`找到 ${view.available_count} 个可下载的剧集。点哪一集，才会下载哪一集。`);
      } else {
        toast(view.last_message || '这次没找到可下载的剧集。');
      }
    } catch (err) {
      toast((err && err.message) || '查找新集失败，请稍后再试。');
      btn.disabled = false;
      btn.textContent = oldText;
      loadFollows();
    }
  }

  async function downloadFollowEpisode(btn) {
    if (btn.disabled) return;
    const id = btn.dataset.followDownload || '';
    const key = btn.dataset.episodeKey || '';
    if (!id || !key) return;
    btn.disabled = true;
    btn.textContent = '正在添加…';
    try {
      const resp = await api('api/follows/' + encodeURIComponent(id) + '/episodes/' + encodeURIComponent(key) + '/download', { method: 'POST' });
      if (resp.follow) replaceFollow(resp.follow);
      if (resp.job && resp.job.id) {
        toast('已开始下载这一集。');
        location.hash = '#/job/' + encodeURIComponent(resp.job.id);
      }
    } catch (err) {
      toast((err && err.message) || '下载没有开始，请稍后再试。');
      btn.disabled = false;
      btn.textContent = '下载这一集';
      loadFollows();
    }
  }

  async function removeFollow(btn) {
    if (btn.disabled) return;
    const id = btn.dataset.followRemove || '';
    const name = btn.dataset.name || '这部剧';
    if (!window.confirm(`不再追《${name}》了吗？\n从清单里已经开始的下载也会被取消。`)) return;
    btn.disabled = true;
    try {
      await api('api/follows/' + encodeURIComponent(id), { method: 'DELETE' });
      toast('已从追剧清单移除。');
      loadFollows();
      refreshStatus();
    } catch (err) {
      toast((err && err.message) || '操作没有成功，请稍后再试。');
      btn.disabled = false;
      loadFollows();
    }
  }

  // ---------- actions ----------
  async function cancelJob(id, btn) {
    if (!id) return;
    const ok = window.confirm('确定要取消这次下载吗？\n已经下载的临时文件会被清理。');
    if (!ok) return;
    if (btn) { btn.disabled = true; btn.textContent = '正在取消…'; }
    try {
      await api('api/jobs/' + encodeURIComponent(id) + '/cancel', { method: 'POST' });
      toast('正在取消，请稍等…');
      if (state.activeView === 'job') loadJob(id); else if (state.activeView === 'jobs') loadJobs();
      refreshStatus();
    } catch (err) {
      toast((err && err.message) || '取消失败，请稍后再试。');
      if (btn) { btn.disabled = false; }
      if (state.activeView === 'job') loadJob(id); else if (state.activeView === 'jobs') loadJobs();
    }
  }

  function bindEvents() {
    $('#search-form').addEventListener('submit', e => {
      e.preventDefault();
      runSearch($('#search-input').value);
    });
    $('#search-input').addEventListener('input', toggleClearButton);
    $('#search-clear').addEventListener('click', () => {
      const input = $('#search-input');
      input.value = '';
      toggleClearButton();
      input.focus();
    });
    $('#empty-retry').addEventListener('click', () => {
      const input = $('#search-input');
      input.focus();
      input.select();
    });
    $('#follow-form').addEventListener('submit', submitFollowForm);
    $('#results-follow').addEventListener('click', e => followFromSearch(e.currentTarget));
    $('#refresh-status').addEventListener('click', async () => {
      await refreshStatus();
      toast(canDownload() ? '状态正常，可以下载。' : '状态已刷新，请看页面提示。');
      if (state.activeView === 'jobs') loadJobs();
    });

    document.addEventListener('click', e => {
      const queryChip = e.target.closest('[data-query]');
      if (queryChip) {
        const q = queryChip.dataset.query || '';
        $('#search-input').value = q;
        toggleClearButton();
        runSearch(q);
        return;
      }
      const downloadBtn = e.target.closest('[data-download]');
      if (downloadBtn) {
        e.preventDefault();
        handleDownloadClick(downloadBtn);
        return;
      }
      const cancelBtn = e.target.closest('[data-cancel-job]');
      if (cancelBtn) {
        e.preventDefault();
        cancelJob(cancelBtn.dataset.cancelJob, cancelBtn);
        return;
      }
      const researchBtn = e.target.closest('[data-research]');
      if (researchBtn) {
        e.preventDefault();
        const q = researchBtn.dataset.research || '';
        state.pendingSearch = q;
        if ((location.hash || '#/') === '#/' || location.hash === '') {
          state.pendingSearch = null;
          $('#search-input').value = q;
          toggleClearButton();
          runSearch(q);
        } else {
          location.hash = '#/';
        }
        return;
      }
      const followSearch = e.target.closest('[data-follow-search]');
      if (followSearch) { e.preventDefault(); searchFollowEpisodes(followSearch); return; }
      const followDownload = e.target.closest('[data-follow-download]');
      if (followDownload) { e.preventDefault(); downloadFollowEpisode(followDownload); return; }
      const followRemove = e.target.closest('[data-follow-remove]');
      if (followRemove) { e.preventDefault(); removeFollow(followRemove); return; }
    });

    window.addEventListener('hashchange', route);
    document.addEventListener('visibilitychange', () => {
      if (document.hidden) return;
      refreshStatus();
      if (state.activeView === 'jobs') loadJobs();
      if (state.activeView === 'follows') loadFollows();
      if (state.activeView === 'job' && state.job && ACTIVE_STATES.has(state.job.state)) loadJob(state.job.id);
    });
  }

  function init() {
    bindEvents();
    loadRecent();
    route();
    refreshStatus();
    setInterval(() => { if (!document.hidden) refreshStatus(); }, 20000);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
